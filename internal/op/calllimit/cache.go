package calllimit

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/model"
)

func itoa(v int) string { return strconv.Itoa(v) }

// limitCache 是全部限额配置的进程内镜像。选路热路径每请求都要判「这行是否满额」，
// 不能每次都查库；配置只在 CRUD 与定时刷新时变化。
type limitCache struct {
	mu     sync.RWMutex
	loaded bool
	all    []model.ModelCallLimit
	// byChannelModel: "channelID:modelName" → 渠道级限额（ModelName 精确或通配 ""）
	byChannelModel map[string][]model.ModelCallLimit
	// byGroupChannelModel: "groupID:channelID:modelName" → 分组级限额
	byGroupChannelModel map[string][]model.ModelCallLimit
	// byGroupChannel: "groupID:channelID" → 分组级限额（含 ModelName 通配 ""）
	byGroupChannel map[string][]model.ModelCallLimit
}

var limits = &limitCache{}

func channelModelKey(channelID int, modelName string) string {
	return itoa(channelID) + ":" + modelName
}

func groupChannelModelKey(groupID, channelID int, modelName string) string {
	return itoa(groupID) + ":" + itoa(channelID) + ":" + modelName
}

func groupChannelKey(groupID, channelID int) string {
	return itoa(groupID) + ":" + itoa(channelID)
}

// Reload 从数据库重新加载限额配置并重建索引。
func Reload(ctx context.Context) error {
	var all []model.ModelCallLimit
	if err := db.GetDB().WithContext(ctx).Find(&all).Error; err != nil {
		return err
	}
	limits.replace(all)
	return nil
}

// ReplaceForTest 直接写入内存配置（不查库），仅测试使用。
func ReplaceForTest(all []model.ModelCallLimit) { limits.replace(all) }

func (c *limitCache) replace(all []model.ModelCallLimit) {
	byCM := make(map[string][]model.ModelCallLimit)
	byGCM := make(map[string][]model.ModelCallLimit)
	byGC := make(map[string][]model.ModelCallLimit)
	for _, l := range all {
		if !l.Enabled() {
			continue
		}
		switch l.Scope {
		case model.ModelCallLimitScopeChannel:
			byCM[channelModelKey(l.ChannelID, l.ModelName)] = append(byCM[channelModelKey(l.ChannelID, l.ModelName)], l)
		case model.ModelCallLimitScopeGroup:
			byGCM[groupChannelModelKey(l.GroupID, l.ChannelID, l.ModelName)] = append(byGCM[groupChannelModelKey(l.GroupID, l.ChannelID, l.ModelName)], l)
			byGC[groupChannelKey(l.GroupID, l.ChannelID)] = append(byGC[groupChannelKey(l.GroupID, l.ChannelID)], l)
		}
	}
	c.mu.Lock()
	c.all = all
	c.byChannelModel = byCM
	c.byGroupChannelModel = byGCM
	c.byGroupChannel = byGC
	c.loaded = true
	c.mu.Unlock()
}

// snapshot 返回当前全部限额的副本。
func snapshot() []model.ModelCallLimit {
	limits.mu.RLock()
	defer limits.mu.RUnlock()
	out := make([]model.ModelCallLimit, len(limits.all))
	copy(out, limits.all)
	return out
}

// Snapshot 返回当前全部限额配置的副本（供其他包读取）。
func Snapshot() []model.ModelCallLimit { return snapshot() }

// loadedOnce 保证启动后至少加载一次（懒加载，不依赖启动顺序）。
func ensureLoaded() {
	limits.mu.RLock()
	ok := limits.loaded
	limits.mu.RUnlock()
	if ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := Reload(ctx); err != nil {
		// 加载失败时保持未加载状态，下次再试；不阻塞请求。
		return
	}
}

// matches 返回 ModelName 精确匹配或通配（""）的限额。
func matches(limit model.ModelCallLimit, modelName string) bool {
	return limit.ModelName == "" || limit.ModelName == modelName
}

// ExhaustedForChannelModel 报告「渠道 × 模型」是否已达当前窗口上限。
// 任一同维度限额满额即视为满（最严格的限额生效）。
func ExhaustedForChannelModel(channelID int, modelName string) bool {
	ensureLoaded()
	limits.mu.RLock()
	entries := limits.byChannelModel[channelModelKey(channelID, modelName)]
	var wildcard []model.ModelCallLimit
	if modelName != "" {
		wildcard = limits.byChannelModel[channelModelKey(channelID, "")]
	}
	limits.mu.RUnlock()

	now := time.Now()
	for _, l := range append(entries, wildcard...) {
		if !matches(l, modelName) {
			continue
		}
		w := WindowAt(l, now)
		if WindowCount(WindowKey(l, w.Start)) >= l.DailyLimit {
			return true
		}
	}
	return false
}

// ExhaustedForGroupChannelModel 报告「分组 × 渠道 × 模型」是否已达当前窗口上限。
func ExhaustedForGroupChannelModel(groupID, channelID int, modelName string) bool {
	if groupID <= 0 {
		return false
	}
	ensureLoaded()
	limits.mu.RLock()
	entries := limits.byGroupChannelModel[groupChannelModelKey(groupID, channelID, modelName)]
	wildcard := limits.byGroupChannel[groupChannelKey(groupID, channelID)]
	limits.mu.RUnlock()

	now := time.Now()
	for _, l := range append(entries, wildcard...) {
		if !matches(l, modelName) {
			continue
		}
		w := WindowAt(l, now)
		if WindowCount(WindowKey(l, w.Start)) >= l.DailyLimit {
			return true
		}
	}
	return false
}

// RecordSuccess 记录一次成功调用：渠道级与分组级的当前窗口各 +1（有对应限额时）。
//
// modelName 用上游真实模型名（与选路判定、分组项 ModelName 同一口径）。
// groupID 为 0 时只记渠道级。
func RecordSuccess(groupID, channelID int, modelName string) {
	if channelID <= 0 || modelName == "" {
		return
	}
	ensureLoaded()
	limits.mu.RLock()
	channelLimits := append([]model.ModelCallLimit(nil), limits.byChannelModel[channelModelKey(channelID, modelName)]...)
	channelLimits = append(channelLimits, limits.byChannelModel[channelModelKey(channelID, "")]...)
	var groupLimits []model.ModelCallLimit
	if groupID > 0 {
		groupLimits = append(groupLimits, limits.byGroupChannelModel[groupChannelModelKey(groupID, channelID, modelName)]...)
		groupLimits = append(groupLimits, limits.byGroupChannel[groupChannelKey(groupID, channelID)]...)
	}
	limits.mu.RUnlock()

	now := time.Now()
	// 同一条限额可能同时命中「精确模型」与「通配模型」两个索引（分组级还有
	// 「分组×渠道×模型」与「分组×渠道」两处），按 ID 去重，保证一次成功调用只计 1。
	seen := make(map[int]struct{}, len(channelLimits)+len(groupLimits))
	record := func(list []model.ModelCallLimit) {
		for _, l := range list {
			if !matches(l, modelName) {
				continue
			}
			if _, dup := seen[l.ID]; dup {
				continue
			}
			seen[l.ID] = struct{}{}
			w := WindowAt(l, now)
			IncrWindow(context.Background(), WindowKey(l, w.Start), l.DailyLimit, w.End)
		}
	}
	record(channelLimits)
	record(groupLimits)
}
