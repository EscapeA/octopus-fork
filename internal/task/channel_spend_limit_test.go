package task

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/model"
	"github.com/lingyuins/octopus/internal/op"
	chop "github.com/lingyuins/octopus/internal/op/channel"
	"github.com/lingyuins/octopus/internal/op/stats"
)

// setupSpendLimitDB 初始化独立 SQLite 库并加载缓存（channel/stats 缓存都依赖 InitCache）。
func setupSpendLimitDB(t *testing.T) {
	t.Helper()
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "spend.db"), false); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := op.InitCache(); err != nil {
		t.Fatalf("InitCache: %v", err)
	}
}

// createTestChannel 直接落库一个最小渠道（绕过 op.Create 的分组/加密依赖）并刷新缓存。
func createTestChannel(t *testing.T, name string, limit float64) model.Channel {
	t.Helper()
	ch := model.Channel{
		Name:       name,
		Type:       0,
		Enabled:    true,
		BaseUrls:   []model.BaseUrl{{URL: "https://example.com"}},
		Model:      "test-model",
		ProxyMode:  model.ProxyUsageModeDirect,
		SpendLimit: limit,
	}
	if err := db.GetDB().Create(&ch).Error; err != nil {
		t.Fatalf("create channel: %v", err)
	}
	if err := chop.RefreshCache(context.Background()); err != nil {
		t.Fatalf("refresh channel cache: %v", err)
	}
	return ch
}

// setChannelSpent 往渠道统计缓存累加消费额（模拟真实转发的计费累加）。
func setChannelSpent(t *testing.T, channelID int, cost float64) {
	t.Helper()
	if err := stats.ChannelUpdate(channelID, model.StatsMetrics{InputCost: cost / 2, OutputCost: cost / 2}); err != nil {
		t.Fatalf("channel stats update: %v", err)
	}
}

func reloadChannel(t *testing.T, id int) model.Channel {
	t.Helper()
	var ch model.Channel
	if err := db.GetDB().First(&ch, id).Error; err != nil {
		t.Fatalf("reload channel: %v", err)
	}
	return ch
}

// 达到额度 -> 自动禁用 + 写自动禁用标记。
func TestEnforceChannelSpendLimitsDisablesWhenReached(t *testing.T) {
	setupSpendLimitDB(t)
	ch := createTestChannel(t, "limit-hit", 10)
	setChannelSpent(t, ch.ID, 12)

	EnforceChannelSpendLimits()

	got := reloadChannel(t, ch.ID)
	if got.Enabled {
		t.Fatalf("channel should be disabled after reaching limit, enabled=%v", got.Enabled)
	}
	if got.SpendLimitAutoDisabledAt == nil {
		t.Fatalf("expected spend_limit_auto_disabled_at to be set")
	}
}

// 未达额度 -> 保持启用。
func TestEnforceChannelSpendLimitsKeepsBelowLimit(t *testing.T) {
	setupSpendLimitDB(t)
	ch := createTestChannel(t, "limit-below", 10)
	setChannelSpent(t, ch.ID, 5)

	EnforceChannelSpendLimits()

	got := reloadChannel(t, ch.ID)
	if !got.Enabled {
		t.Fatalf("channel should stay enabled below limit")
	}
	if got.SpendLimitAutoDisabledAt != nil {
		t.Fatalf("auto-disabled flag should be nil below limit")
	}
}

// 额度为 0 -> 不限制，永不自动禁用。
func TestEnforceChannelSpendLimitsZeroMeansUnlimited(t *testing.T) {
	setupSpendLimitDB(t)
	ch := createTestChannel(t, "limit-zero", 0)
	setChannelSpent(t, ch.ID, 1000)

	EnforceChannelSpendLimits()

	got := reloadChannel(t, ch.ID)
	if !got.Enabled {
		t.Fatalf("zero spend_limit must not disable the channel")
	}
}

// 已带自动禁用标记（已处理过） -> 即便仍超限也不重复处理。
func TestEnforceChannelSpendLimitsIdempotentWhenAlreadyFlagged(t *testing.T) {
	setupSpendLimitDB(t)
	ch := createTestChannel(t, "limit-flag", 10)
	setChannelSpent(t, ch.ID, 12)
	// 手动启用并预置自动禁用标记：模拟「曾达额禁用→被重新启用但标记仍在」的状态。
	now := time.Now()
	if err := db.GetDB().Model(&model.Channel{}).Where("id = ?", ch.ID).
		Updates(map[string]any{"enabled": true, "spend_limit_auto_disabled_at": now}).Error; err != nil {
		t.Fatalf("preset flag: %v", err)
	}
	if err := chop.RefreshCache(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}

	EnforceChannelSpendLimits()

	got := reloadChannel(t, ch.ID)
	if !got.Enabled {
		t.Fatalf("flagged channel must not be disabled again by the task")
	}
}

// 修改额度（op.Update 带 spend_limit）会清空自动禁用标记，从而可重新触发。
func TestChannelUpdateSpendLimitClearsFlag(t *testing.T) {
	setupSpendLimitDB(t)
	ch := createTestChannel(t, "limit-reset", 10)
	now := time.Now()
	if err := db.GetDB().Model(&model.Channel{}).Where("id = ?", ch.ID).
		Updates(map[string]any{"enabled": false, "spend_limit_auto_disabled_at": now}).Error; err != nil {
		t.Fatalf("preset: %v", err)
	}
	if err := chop.RefreshCache(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	newLimit := 20.0
	if _, err := op.ChannelUpdate(&model.ChannelUpdateRequest{ID: ch.ID, SpendLimit: &newLimit}, t.Context()); err != nil {
		t.Fatalf("update: %v", err)
	}
	got := reloadChannel(t, ch.ID)
	if got.SpendLimit != 20 {
		t.Fatalf("spend_limit = %v, want 20", got.SpendLimit)
	}
	if got.SpendLimitAutoDisabledAt != nil {
		t.Fatalf("changing spend_limit must clear auto-disabled flag")
	}
}
