package calllimit

import (
	"testing"
	"time"

	"github.com/lingyuins/octopus/internal/model"
)

// 非 0 点重置：20:00 为界，19:59 属于前一天开始的窗口。
func TestWindowAtNonMidnightReset(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	limit := model.ModelCallLimit{Scope: model.ModelCallLimitScopeChannel, ChannelID: 1, DailyLimit: 5, ResetHour: 20}
	cases := []struct {
		name  string
		now   time.Time
		start time.Time
		end   time.Time
	}{
		{
			name:  "before reset belongs to yesterday window",
			now:   time.Date(2026, 12, 12, 19, 59, 0, 0, loc),
			start: time.Date(2026, 12, 11, 20, 0, 0, 0, loc),
			end:   time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
		},
		{
			name:  "exactly at reset starts new window",
			now:   time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
			start: time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
			end:   time.Date(2026, 12, 13, 20, 0, 0, 0, loc),
		},
		{
			name:  "after reset in same window",
			now:   time.Date(2026, 12, 13, 9, 0, 0, 0, loc),
			start: time.Date(2026, 12, 12, 20, 0, 0, 0, loc),
			end:   time.Date(2026, 12, 13, 20, 0, 0, 0, loc),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			limit.Timezone = "Asia/Shanghai"
			w := WindowAt(limit, tc.now)
			if w.Start != tc.start.Unix() || w.End != tc.end.Unix() {
				t.Fatalf("window = [%s, %s), want [%s, %s)",
					time.Unix(w.Start, 0).In(loc), time.Unix(w.End, 0).In(loc), tc.start, tc.end)
			}
		})
	}
}

// 默认重置时刻 00:00：同一天内是同一窗口，跨日换窗口。
func TestWindowAtMidnightDefault(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	limit := model.ModelCallLimit{Scope: model.ModelCallLimitScopeChannel, ChannelID: 1, DailyLimit: 5, Timezone: "Asia/Shanghai"}
	a := WindowAt(limit, time.Date(2026, 12, 12, 0, 1, 0, 0, loc))
	b := WindowAt(limit, time.Date(2026, 12, 12, 23, 59, 0, 0, loc))
	c := WindowAt(limit, time.Date(2026, 12, 13, 0, 1, 0, 0, loc))
	if a.Start != b.Start {
		t.Fatalf("same day should share window: %d vs %d", a.Start, b.Start)
	}
	if c.Start != a.End {
		t.Fatalf("next day window should start at previous end: %d vs %d", c.Start, a.End)
	}
}

// 不同限额各自的重置时间互不影响，key 也不冲突。
func TestWindowKeyDistinctPerLimit(t *testing.T) {
	a := model.ModelCallLimit{ID: 1, Scope: model.ModelCallLimitScopeChannel, ChannelID: 2, ModelName: "m", DailyLimit: 1}
	b := model.ModelCallLimit{ID: 2, Scope: model.ModelCallLimitScopeChannel, ChannelID: 2, ModelName: "m", DailyLimit: 1}
	if WindowKey(a, 100) != WindowKey(b, 100) {
		// 同一目标同一窗口共用计数是对的：两条限额看同一份计数，取最严格者。
		t.Fatalf("same target and window should share counter key")
	}
	g := model.ModelCallLimit{ID: 3, Scope: model.ModelCallLimitScopeGroup, GroupID: 9, ChannelID: 2, ModelName: "m", DailyLimit: 1}
	if WindowKey(g, 100) == WindowKey(a, 100) {
		t.Fatalf("group and channel scope must not share counter key")
	}
	if WindowKey(a, 100) == WindowKey(a, 200) {
		t.Fatalf("different windows must not share counter key")
	}
}

// 计数器：自增、过期回收、前缀清理。
func TestCounterBasics(t *testing.T) {
	c := &Counter{entries: make(map[string]*counterEntry)}
	end := time.Now().Add(time.Hour).Unix()
	if got := c.Incr("k", 3, end); got != 1 {
		t.Fatalf("first incr = %d, want 1", got)
	}
	if got := c.Incr("k", 3, end); got != 2 {
		t.Fatalf("second incr = %d, want 2", got)
	}
	if got := c.Get("k"); got != 2 {
		t.Fatalf("get = %d, want 2", got)
	}
	c.Reset("k")
	if got := c.Get("k"); got != 0 {
		t.Fatalf("after reset = %d, want 0", got)
	}
	c.Incr("group:1:2:m:1", 1, end)
	c.Incr("group:1:2:m:2", 1, end)
	c.Incr("channel:0:2:m:1", 1, end)
	c.ResetByPrefix("group:1:")
	if got := c.Get("group:1:2:m:1"); got != 0 {
		t.Fatalf("prefix reset left %d", got)
	}
	if got := c.Get("channel:0:2:m:1"); got != 1 {
		t.Fatalf("prefix reset touched other scope: %d", got)
	}
}

// 选路判定：渠道级满额只影响该模型，不影响同渠道其他模型。
func TestExhaustedIsPerChannelModel(t *testing.T) {
	SetCounterForTest(&Counter{entries: make(map[string]*counterEntry)})
	t.Cleanup(func() { SetCounterForTest(defaultCounter) })
	limit := model.ModelCallLimit{ID: 1, Scope: model.ModelCallLimitScopeChannel, ChannelID: 7, ModelName: "gpt-x", DailyLimit: 2, Timezone: "Asia/Shanghai"}
	ReplaceForTest([]model.ModelCallLimit{limit})

	RecordSuccess(0, 7, "gpt-x")
	RecordSuccess(0, 7, "gpt-x")
	if !ExhaustedForChannelModel(7, "gpt-x") {
		t.Fatalf("gpt-x should be exhausted after 2 calls")
	}
	if ExhaustedForChannelModel(7, "other-model") {
		t.Fatalf("other model on same channel must stay available")
	}
	if ExhaustedForChannelModel(8, "gpt-x") {
		t.Fatalf("same model on another channel must stay available")
	}
}

// 分组级：同渠道同模型在其他分组不受影响。
func TestExhaustedIsPerGroup(t *testing.T) {
	SetCounterForTest(&Counter{entries: make(map[string]*counterEntry)})
	t.Cleanup(func() { SetCounterForTest(defaultCounter) })
	limit := model.ModelCallLimit{ID: 2, Scope: model.ModelCallLimitScopeGroup, GroupID: 5, ChannelID: 7, ModelName: "m", DailyLimit: 1, Timezone: "Asia/Shanghai"}
	ReplaceForTest([]model.ModelCallLimit{limit})

	RecordSuccess(5, 7, "m")
	if !ExhaustedForGroupChannelModel(5, 7, "m") {
		t.Fatalf("group 5 should be exhausted")
	}
	if ExhaustedForGroupChannelModel(6, 7, "m") {
		t.Fatalf("group 6 must not be affected")
	}
	if ExhaustedForChannelModel(7, "m") {
		t.Fatalf("channel-level must not be affected by group-level limit")
	}
}

// 通配模型名（"")覆盖该渠道下所有模型。
func TestWildcardModelName(t *testing.T) {
	SetCounterForTest(&Counter{entries: make(map[string]*counterEntry)})
	t.Cleanup(func() { SetCounterForTest(defaultCounter) })
	limit := model.ModelCallLimit{ID: 3, Scope: model.ModelCallLimitScopeChannel, ChannelID: 7, ModelName: "", DailyLimit: 1, Timezone: "Asia/Shanghai"}
	ReplaceForTest([]model.ModelCallLimit{limit})
	RecordSuccess(0, 7, "any-model")
	if !ExhaustedForChannelModel(7, "any-model") {
		t.Fatalf("wildcard limit should exhaust every model on the channel")
	}
}

// 窗口滚动后自动放行（无需清零任务）。
func TestWindowRolloverReleases(t *testing.T) {
	SetCounterForTest(&Counter{entries: make(map[string]*counterEntry)})
	t.Cleanup(func() { SetCounterForTest(defaultCounter) })
	limit := model.ModelCallLimit{ID: 4, Scope: model.ModelCallLimitScopeChannel, ChannelID: 9, ModelName: "m", DailyLimit: 1, Timezone: "Asia/Shanghai"}
	ReplaceForTest([]model.ModelCallLimit{limit})

	now := time.Now()
	w := WindowAt(limit, now)
	IncrWindow(nil, WindowKey(limit, w.Start), limit.DailyLimit, w.End)
	if !ExhaustedForChannelModel(9, "m") {
		t.Fatalf("should be exhausted in current window")
	}
	// 模拟窗口已滚动：把计数写到上一个窗口。
	counter().Reset(WindowKey(limit, w.Start))
	prev := w.Start - 86400
	IncrWindow(nil, WindowKey(limit, prev), limit.DailyLimit, w.Start)
	if ExhaustedForChannelModel(9, "m") {
		t.Fatalf("previous window count must not block the new window")
	}
}

// 回归：同一条分组限额只应计 1 次。分组限额同时登记在「分组×渠道×模型」与
// 「分组×渠道」两个索引里，曾因此被自增两次（计数翻倍）。
func TestRecordSuccessCountsOncePerLimit(t *testing.T) {
	SetCounterForTest(&Counter{entries: make(map[string]*counterEntry)})
	t.Cleanup(func() { SetCounterForTest(defaultCounter) })
	limit := model.ModelCallLimit{ID: 11, Scope: model.ModelCallLimitScopeGroup, GroupID: 5, ChannelID: 7, ModelName: "m", DailyLimit: 10, Timezone: "Asia/Shanghai"}
	ReplaceForTest([]model.ModelCallLimit{limit})

	RecordSuccess(5, 7, "m")

	w := WindowAt(limit, time.Now())
	if got := WindowCount(WindowKey(limit, w.Start)); got != 1 {
		t.Fatalf("one successful call must count once, got %d", got)
	}
}

// 参数校验。
func TestNormalizeValidation(t *testing.T) {
	bad := []model.ModelCallLimitUpsertRequest{
		{Scope: "bogus", ChannelID: 1},
		{Scope: model.ModelCallLimitScopeGroup, ChannelID: 1},                       // 缺 group_id
		{Scope: model.ModelCallLimitScopeChannel, ChannelID: 0},                      // 缺 channel_id
		{Scope: model.ModelCallLimitScopeChannel, ChannelID: 1, DailyLimit: -1},      // 负数
		{Scope: model.ModelCallLimitScopeChannel, ChannelID: 1, ResetHour: ptr(24)},  // 越界
		{Scope: model.ModelCallLimitScopeChannel, ChannelID: 1, Timezone: ptr("Not/AZone")},
	}
	for i, req := range bad {
		if _, err := Normalize(req); err == nil {
			t.Fatalf("case %d should fail validation", i)
		}
	}
	hour := 20
	ok, err := Normalize(model.ModelCallLimitUpsertRequest{
		Scope: model.ModelCallLimitScopeGroup, GroupID: 3, ChannelID: 4, ModelName: " m ", DailyLimit: 10, ResetHour: &hour,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ok.ModelName != "m" || ok.ResetHour != 20 || ok.GroupID != 3 {
		t.Fatalf("normalize result wrong: %+v", ok)
	}
	// 渠道级强制 GroupID=0。
	chOnly, _ := Normalize(model.ModelCallLimitUpsertRequest{Scope: model.ModelCallLimitScopeChannel, GroupID: 99, ChannelID: 4})
	if chOnly.GroupID != 0 {
		t.Fatalf("channel scope must zero group_id, got %d", chOnly.GroupID)
	}
}

func ptr[T any](v T) *T { return &v }
