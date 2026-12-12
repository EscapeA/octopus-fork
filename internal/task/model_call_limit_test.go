package task

import (
	"context"
	"testing"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/model"
	"github.com/lingyuins/octopus/internal/op/calllimit"
	"github.com/lingyuins/octopus/internal/op/group"
)

// 端到端：真实 SQLite + 迁移 → 达额禁用分组项 → 窗口滚动后自动恢复。
func TestModelCallLimitEnforceEndToEnd(t *testing.T) {
	if err := db.InitDB("sqlite", "file::memory:?cache=shared", false); err != nil {
		t.Fatalf("init db: %v", err)
	}

	ctx := context.Background()
	conn := db.GetDB()

	// 给定分组项一个启用行（限额任务会把它关掉）。
	ch := model.Channel{Name: "e2e-channel", Enabled: true}
	if err := conn.WithContext(ctx).Create(&ch).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	g := model.Group{Name: "e2e-group", EndpointType: "chat", Mode: model.GroupModeRoundRobin}
	if err := conn.WithContext(ctx).Create(&g).Error; err != nil {
		t.Fatalf("create group: %v", err)
	}
	item := model.GroupItem{GroupID: g.ID, ChannelID: ch.ID, ModelName: "m1", Priority: 1, Weight: 1}
	if err := conn.WithContext(ctx).Create(&item).Error; err != nil {
		t.Fatalf("create item: %v", err)
	}
	if err := group.RefreshAllCache(ctx); err != nil {
		t.Fatalf("refresh cache: %v", err)
	}

	// 分组级限额：1 次/日，重置时刻取「当前时刻之后 2 小时」的整点，
	// 保证测试期间不会意外跨窗口。
	now := time.Now().In(calllimit.Location(model.ModelCallLimit{}))
	reset := now.Truncate(time.Hour).Add(3 * time.Hour)
	limit := model.ModelCallLimit{
		Scope:      model.ModelCallLimitScopeGroup,
		GroupID:    g.ID,
		ChannelID:  ch.ID,
		ModelName:  "m1",
		DailyLimit: 1,
		ResetHour:  reset.Hour(),
		Timezone:   now.Location().String(),
	}
	if err := conn.WithContext(ctx).Create(&limit).Error; err != nil {
		t.Fatalf("create limit: %v", err)
	}
	if err := calllimit.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}

	// 一次成功调用 → 达额。
	calllimit.RecordSuccess(g.ID, ch.ID, "m1")
	if !calllimit.ExhaustedForGroupChannelModel(g.ID, ch.ID, "m1") {
		t.Fatalf("group limit should be exhausted after 1 call")
	}

	// 跑一次任务：该分组项应被自动禁用并打上标记，且缓存里的行被摘掉。
	EnforceModelCallLimits()
	var got model.GroupItem
	if err := conn.First(&got, item.ID).Error; err != nil {
		t.Fatalf("reload item: %v", err)
	}
	if got.IsEnabled() {
		t.Fatalf("item should be auto-disabled at limit")
	}
	if got.AutoDisabledByLimitAt == nil || got.AutoDisabledLimitID != limit.ID {
		t.Fatalf("auto-disable mark missing: at=%v limitID=%d", got.AutoDisabledByLimitAt, got.AutoDisabledLimitID)
	}
	if grp, err := group.GroupGetEnabledMapByEndpoint("chat", g.Name, ctx); err == nil {
		if len(grp.Items) != 0 {
			t.Fatalf("group cache should no longer expose the disabled item, got %d items", len(grp.Items))
		}
	}

	// 模拟窗口滚动：把计数清掉（新窗口从 0 开始），任务应恢复启用并清标记。
	w := calllimit.WindowAt(limit, time.Now())
	calllimit.DefaultCounter().Reset(calllimit.WindowKey(limit, w.Start))
	EnforceModelCallLimits()

	// 重新用零值结构体查询：GORM 把 NULL 扫进已有指针字段时会保留旧值，
	// 复用上面的 got 会读到陈旧的 AutoDisabledByLimitAt（库里其实已是 NULL）。
	var restored model.GroupItem
	if err := conn.First(&restored, item.ID).Error; err != nil {
		t.Fatalf("reload item: %v", err)
	}
	if !restored.IsEnabled() {
		t.Fatalf("item should be restored after window reset")
	}
	if restored.AutoDisabledByLimitAt != nil || restored.AutoDisabledLimitID != 0 {
		t.Fatalf("auto-disable mark should be cleared after restore: at=%v limitID=%d", restored.AutoDisabledByLimitAt, restored.AutoDisabledLimitID)
	}
}

// 渠道级限额不改动任何分组项/渠道状态，只在选路判定上生效。
func TestChannelCallLimitDoesNotDisableChannel(t *testing.T) {
	if err := db.InitDB("sqlite", "file::memory:?cache=shared", false); err != nil {
		t.Fatalf("init db: %v", err)
	}
	conn := db.GetDB()
	ctx := context.Background()

	ch := model.Channel{Name: "c2", Enabled: true}
	if err := conn.WithContext(ctx).Create(&ch).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	limit := model.ModelCallLimit{Scope: model.ModelCallLimitScopeChannel, ChannelID: ch.ID, ModelName: "m1", DailyLimit: 1}
	if err := conn.WithContext(ctx).Create(&limit).Error; err != nil {
		t.Fatalf("create limit: %v", err)
	}
	if err := calllimit.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	calllimit.RecordSuccess(0, ch.ID, "m1")
	EnforceModelCallLimits()

	var got model.Channel
	if err := conn.First(&got, ch.ID).Error; err != nil {
		t.Fatalf("reload channel: %v", err)
	}
	if !got.Enabled {
		t.Fatalf("channel must stay enabled when only a model limit is reached")
	}
	if !calllimit.ExhaustedForChannelModel(ch.ID, "m1") {
		t.Fatalf("model should be exhausted")
	}
	if calllimit.ExhaustedForChannelModel(ch.ID, "m2") {
		t.Fatalf("other model on the same channel must stay routable")
	}
}
