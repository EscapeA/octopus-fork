package calllimit

import (
	"context"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"strings"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/model"
	ch "github.com/lingyuins/octopus/internal/op/channel"
)

// refreshGroupCache 是分组缓存刷新的注入点：calllimit 不能 import group
// （group 的选路收窄要读 calllimit 的计数，反向 import 会成环），
// 由 group 包在 init 时设置。
var refreshGroupCache = func(ctx context.Context, groupID int) {}

// SetGroupCacheRefresher 由 group 包注入缓存刷新实现。
func SetGroupCacheRefresher(fn func(ctx context.Context, groupID int)) {
	if fn != nil {
		refreshGroupCache = fn
	}
}

// ErrInvalidLimit 表示请求参数不合法（由 handler 映射成 400）。
var ErrInvalidLimit = errors.New("invalid call limit")

// Normalize 校验并补全一行限额配置。
func Normalize(req model.ModelCallLimitUpsertRequest) (model.ModelCallLimit, error) {
	scope := strings.TrimSpace(req.Scope)
	if scope != model.ModelCallLimitScopeChannel && scope != model.ModelCallLimitScopeGroup {
		return model.ModelCallLimit{}, fmt.Errorf("%w: scope must be channel or group", ErrInvalidLimit)
	}
	if req.ChannelID <= 0 {
		return model.ModelCallLimit{}, fmt.Errorf("%w: channel_id is required", ErrInvalidLimit)
	}
	if scope == model.ModelCallLimitScopeGroup && req.GroupID <= 0 {
		return model.ModelCallLimit{}, fmt.Errorf("%w: group_id is required for group scope", ErrInvalidLimit)
	}
	if req.DailyLimit < 0 {
		return model.ModelCallLimit{}, fmt.Errorf("%w: daily_limit must be >= 0", ErrInvalidLimit)
	}
	limit := model.ModelCallLimit{
		ID:         req.ID,
		Scope:      scope,
		GroupID:    req.GroupID,
		ChannelID:  req.ChannelID,
		ModelName:  strings.TrimSpace(req.ModelName),
		DailyLimit: req.DailyLimit,
	}
	if scope == model.ModelCallLimitScopeChannel {
		limit.GroupID = 0
	}
	if req.ResetHour != nil {
		if *req.ResetHour < 0 || *req.ResetHour > 23 {
			return model.ModelCallLimit{}, fmt.Errorf("%w: reset_hour must be 0-23", ErrInvalidLimit)
		}
		limit.ResetHour = *req.ResetHour
	}
	if req.ResetMinute != nil {
		if *req.ResetMinute < 0 || *req.ResetMinute > 59 {
			return model.ModelCallLimit{}, fmt.Errorf("%w: reset_minute must be 0-59", ErrInvalidLimit)
		}
		limit.ResetMinute = *req.ResetMinute
	}
	if req.Timezone != nil {
		tz := strings.TrimSpace(*req.Timezone)
		if tz != "" {
			if _, err := time.LoadLocation(tz); err != nil {
				return model.ModelCallLimit{}, fmt.Errorf("%w: unknown timezone %q", ErrInvalidLimit, tz)
			}
		}
		limit.Timezone = tz
	}
	if req.Note != nil {
		limit.Note = strings.TrimSpace(*req.Note)
	}
	return limit, nil
}

// Upsert 创建或更新一行限额（按 scope+group+channel+model 唯一键）。
// 更新时保留未携带字段的旧值（重置时间/时区/备注）。
func Upsert(ctx context.Context, req model.ModelCallLimitUpsertRequest) (*model.ModelCallLimit, error) {
	normalized, err := Normalize(req)
	if err != nil {
		return nil, err
	}
	var existing model.ModelCallLimit
	q := db.GetDB().WithContext(ctx).Where("scope = ? AND group_id = ? AND channel_id = ? AND model_name = ?",
		normalized.Scope, normalized.GroupID, normalized.ChannelID, normalized.ModelName)
	if err := q.First(&existing).Error; err == nil {
		normalized.ID = existing.ID
		// 未携带的字段沿用旧值。
		if req.ResetHour == nil {
			normalized.ResetHour = existing.ResetHour
		}
		if req.ResetMinute == nil {
			normalized.ResetMinute = existing.ResetMinute
		}
		if req.Timezone == nil {
			normalized.Timezone = existing.Timezone
		}
		if req.Note == nil {
			normalized.Note = existing.Note
		}
		normalized.CreatedAt = existing.CreatedAt
	}
	if err := db.GetDB().WithContext(ctx).Save(&normalized).Error; err != nil {
		return nil, fmt.Errorf("save call limit: %w", err)
	}
	if err := Reload(ctx); err != nil {
		return nil, fmt.Errorf("reload call limits: %w", err)
	}
	return &normalized, nil
}

// Delete 删除一行限额，并清理其计数与挂在分组项上的自动禁用标记。
//
// 自动禁用标记不在这里恢复启用：限额被删后该行保持禁用，由用户决定是否重新启用
// （与「用户手动禁用优先」的语义一致），但标记会被清空，避免下次重置任务误恢复。
func Delete(ctx context.Context, id int) error {
	var existing model.ModelCallLimit
	if err := db.GetDB().WithContext(ctx).First(&existing, id).Error; err != nil {
		return fmt.Errorf("call limit not found: %w", err)
	}
	if err := db.GetDB().WithContext(ctx).Delete(&model.ModelCallLimit{}, id).Error; err != nil {
		return err
	}
	counter().ResetByPrefix(existing.Scope + ":")
	if err := db.GetDB().WithContext(ctx).Model(&model.GroupItem{}).
		Where("auto_disabled_limit_id = ?", id).
		Updates(map[string]any{"auto_disabled_limit_id": 0, "auto_disabled_by_limit_at": gorm.Expr("NULL")}).Error; err != nil {
		return err
	}
	refreshGroupCache(ctx, existing.GroupID)
	return Reload(ctx)
}

// Reset 手动清零某条限额当前窗口的计数。
func Reset(ctx context.Context, id int) error {
	var existing model.ModelCallLimit
	if err := db.GetDB().WithContext(ctx).First(&existing, id).Error; err != nil {
		return fmt.Errorf("call limit not found: %w", err)
	}
	w := WindowAt(existing, time.Now())
	counter().Reset(WindowKey(existing, w.Start))
	return nil
}

// List 返回全部限额 + 当前窗口实时计数（带渠道/分组名），用于管理界面。
func List(ctx context.Context) ([]model.ModelCallLimitView, error) {
	if err := Reload(ctx); err != nil {
		return nil, err
	}
	all := snapshot()
	now := time.Now()
	views := make([]model.ModelCallLimitView, 0, len(all))
	for _, l := range all {
		w := WindowAt(l, now)
		used := WindowCount(WindowKey(l, w.Start))
		v := model.ModelCallLimitView{
			ModelCallLimit: l,
			Used:           used,
			WindowStart:    w.Start,
			WindowEnd:      w.End,
			NextResetAt:    w.End,
		}
		if l.DailyLimit > 0 {
			v.Remaining = l.DailyLimit - used
			if v.Remaining < 0 {
				v.Remaining = 0
			}
			v.Exceeded = used >= l.DailyLimit
		}
		if c, ok := ch.GetCache().Get(l.ChannelID); ok {
			v.ChannelName = c.Name
		}
		if l.Scope == model.ModelCallLimitScopeGroup && l.GroupID > 0 {
			var g model.Group
			if err := db.GetDB().WithContext(ctx).First(&g, l.GroupID).Error; err == nil {
				v.GroupName = g.Name
			}
			var item model.GroupItem
			if err := db.GetDB().WithContext(ctx).
				Where("group_id = ? AND channel_id = ? AND model_name = ?", l.GroupID, l.ChannelID, l.ModelName).
				First(&item).Error; err == nil && item.AutoDisabledByLimitAt != nil {
				ts := item.AutoDisabledByLimitAt.Unix()
				v.AutoDisabledAt = &ts
			}
		}
		views = append(views, v)
	}
	return views, nil
}
