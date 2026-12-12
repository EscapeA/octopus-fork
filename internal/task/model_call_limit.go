package task

import (
	"context"
	"fmt"
	"gorm.io/gorm"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/model"
	"github.com/lingyuins/octopus/internal/op/calllimit"
	"github.com/lingyuins/octopus/internal/op/group"
	"github.com/lingyuins/octopus/internal/op/notification"
	"github.com/lingyuins/octopus/internal/utils/log"
)

// TaskModelCallLimit 是定时任务的注册名。
const TaskModelCallLimit = "model_call_limit"

// Enforce 是每分钟执行一次的限额任务：
//
//  1. 分组级限额已满 → 把对应分组项 enabled=false，写自动禁用标记，刷缓存并发通知；
//  2. 带着自动禁用标记、但当前窗口已滚动（或限额已被删除/改小到不再满）的行 → 恢复启用。
//
// 渠道级限额不需要「禁用」动作（渠道整体不能动）：它在选路收窄里生效，只发一次性通知。
//
// 去重：自动禁用标记非空就不再重复处理；恢复时清空标记。
// 与用户手动操作的关系：用户手动启用/禁用会清空标记（见 group 包），因此不会被本任务抢回去。
func EnforceModelCallLimits() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	if err := calllimit.Reload(ctx); err != nil {
		log.Errorf("call limit: failed to reload limits: %v", err)
		return
	}
	all := calllimit.Snapshot()
	now := time.Now()

	// 1) 达额 → 自动禁用。
	disabledGroups := make(map[int]struct{})
	notified := make(map[int]struct{})
	for _, l := range all {
		if !l.Enabled() {
			continue
		}
		w := calllimit.WindowAt(l, now)
		if calllimit.WindowCount(calllimit.WindowKey(l, w.Start)) < l.DailyLimit {
			continue
		}
		if l.Scope == model.ModelCallLimitScopeGroup {
			if disableGroupItem(ctx, l, w, now) {
				disabledGroups[l.GroupID] = struct{}{}
			}
			if _, ok := notified[l.ID]; !ok {
				notified[l.ID] = struct{}{}
			}
			continue
		}
		// 渠道级：只发一次通知（用标记行去重：同一窗口同一限额只通知一次）。
		if markChannelLimitNotified(ctx, l, w) {
			sendLimitNotification(ctx, l, w, "channel")
		}
	}
	for gid := range disabledGroups {
		if err := group.RefreshCacheByID(gid, ctx); err != nil {
			log.Warnf("call limit: group %d cache refresh failed: %v", gid, err)
		}
	}

	// 2) 窗口已滚动 / 限额已失效 → 自动恢复。
	restoreExpired(ctx, now)
}

// disableGroupItem 禁用一行分组项（若它还没被本限额禁用），返回是否真的改了。
func disableGroupItem(ctx context.Context, l model.ModelCallLimit, w calllimit.Window, now time.Time) bool {
	var item model.GroupItem
	err := db.GetDB().WithContext(ctx).
		Where("group_id = ? AND channel_id = ? AND model_name = ?", l.GroupID, l.ChannelID, l.ModelName).
		First(&item).Error
	if err != nil {
		return false
	}
	if item.AutoDisabledByLimitAt != nil {
		// 已被（可能是另一条）限额禁用：只更新归属限额，避免两条限额互相覆盖后恢复错乱。
		if item.AutoDisabledLimitID != l.ID {
			if err := db.GetDB().WithContext(ctx).Model(&model.GroupItem{}).Where("id = ?", item.ID).
				Update("auto_disabled_limit_id", l.ID).Error; err != nil {
				log.Warnf("call limit: failed to rebind auto-disable owner on item %d: %v", item.ID, err)
			}
		}
		return false
	}
	enabled := false
	if err := db.GetDB().WithContext(ctx).Model(&model.GroupItem{}).Where("id = ?", item.ID).
		Updates(map[string]any{
			"enabled":                   enabled,
			"auto_disabled_by_limit_at": now,
			"auto_disabled_limit_id":    l.ID,
		}).Error; err != nil {
		log.Errorf("call limit: failed to auto-disable group item %d (group %d channel %d model %s): %v",
			item.ID, l.GroupID, l.ChannelID, l.ModelName, err)
		return false
	}
	log.Infof("call limit: auto-disabled group item %d (group=%d channel=%d model=%s) reached %d/%d, next reset %s",
		item.ID, l.GroupID, l.ChannelID, l.ModelName, l.DailyLimit, l.DailyLimit, time.Unix(w.End, 0).Format(time.RFC3339))
	sendLimitNotification(ctx, l, w, "group")
	return true
}

// restoreExpired 恢复「窗口已滚动或限额已不再满」的自动禁用行。
func restoreExpired(ctx context.Context, now time.Time) {
	var items []model.GroupItem
	if err := db.GetDB().WithContext(ctx).
		Where("auto_disabled_by_limit_at IS NOT NULL AND auto_disabled_limit_id > 0").
		Find(&items).Error; err != nil {
		log.Errorf("call limit: failed to query auto-disabled items: %v", err)
		return
	}
	if len(items) == 0 {
		return
	}
	byID := make(map[int]model.ModelCallLimit, len(calllimit.Snapshot()))
	for _, l := range calllimit.Snapshot() {
		byID[l.ID] = l
	}
	touched := make(map[int]struct{})
	for _, item := range items {
		l, ok := byID[item.AutoDisabledLimitID]
		if !ok {
			// 限额已删除：Delete 已清标记；这里兜底清一次，保持行禁用（由用户决定是否重开）。
			if err := db.GetDB().WithContext(ctx).Model(&model.GroupItem{}).Where("id = ?", item.ID).
				Updates(map[string]any{"auto_disabled_limit_id": 0, "auto_disabled_by_limit_at": gorm.Expr("NULL")}).Error; err != nil {
				log.Warnf("call limit: failed to clear stale auto-disable mark on item %d: %v", item.ID, err)
			}
			continue
		}
		w := calllimit.WindowAt(l, now)
		current := calllimit.WindowCount(calllimit.WindowKey(l, w.Start))
		// 仍在原窗口且仍满额 → 保持禁用；否则恢复。
		if now.Unix() < w.End && current >= l.DailyLimit {
			continue
		}
		if err := db.GetDB().WithContext(ctx).Model(&model.GroupItem{}).Where("id = ?", item.ID).
			Updates(map[string]any{
				"enabled":                   true,
				"auto_disabled_by_limit_at": gorm.Expr("NULL"),
				"auto_disabled_limit_id":    0,
			}).Error; err != nil {
			log.Errorf("call limit: failed to restore group item %d: %v", item.ID, err)
			continue
		}
		touched[l.GroupID] = struct{}{}
		log.Infof("call limit: restored group item %d (group=%d channel=%d model=%s) after window reset (used=%d limit=%d)",
			item.ID, l.GroupID, l.ChannelID, l.ModelName, current, l.DailyLimit)
	}
	for gid := range touched {
		if err := group.RefreshCacheByID(gid, ctx); err != nil {
			log.Warnf("call limit: group %d cache refresh failed: %v", gid, err)
		}
	}
}

// markChannelLimitNotified 在渠道级限额的窗口里打一个一次性通知标记，返回是否首次。
func markChannelLimitNotified(ctx context.Context, l model.ModelCallLimit, w calllimit.Window) bool {
	key := fmt.Sprintf("notified:%d:%d", l.ID, w.Start)
	if calllimit.WindowCount(key) > 0 {
		return false
	}
	calllimit.IncrWindow(ctx, key, 1, w.End)
	return true
}

// sendLimitNotification 写入应用内通知（外部投递由通知策略决定）。
func sendLimitNotification(ctx context.Context, l model.ModelCallLimit, w calllimit.Window, scope string) {
	metadata := fmt.Sprintf(`{"limit_id":%d,"scope":"%s","group_id":%d,"channel_id":%d,"model_name":%q,"daily_limit":%d,"window_end":%d}`,
		l.ID, scope, l.GroupID, l.ChannelID, l.ModelName, l.DailyLimit, w.End)
	n := &model.Notification{
		Type:         model.NotificationTypeCallLimit,
		Severity:     model.NotificationSeverityWarning,
		Source:       scope,
		SourceID:     fmt.Sprintf("%d", l.ID),
		DedupeKey:    fmt.Sprintf("call_limit:%d:%d", l.ID, w.Start),
		MetadataJSON: metadata,
		Link:         "group",
	}
	if scope == "channel" {
		n.Link = "channel"
	}
	notification.SetMessage(n, notification.KeyModelCallLimit, notification.KeyModelCallLimit,
		map[string]any{"scope": scope},
		map[string]any{"scope": scope, "model": l.ModelName, "channel": l.ChannelID, "group": l.GroupID, "limit": l.DailyLimit},
		[]any{scope},
		[]any{scope, l.ModelName, l.ChannelID, l.GroupID, l.DailyLimit},
	)
	if err := notification.Create(ctx, n); err != nil {
		log.Warnf("call limit: failed to create notification for limit %d: %v", l.ID, err)
	}
}
