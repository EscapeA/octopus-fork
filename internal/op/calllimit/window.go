package calllimit

import (
	"fmt"
	"time"

	"github.com/lingyuins/octopus/internal/model"
	st "github.com/lingyuins/octopus/internal/op/stats"
)

// Window 是某条限额当前生效的时间窗口。
//
// 窗口以「每天的重置时刻」为界：ResetHour:ResetMinute（在 limit 时区）之后开始新窗口，
// 到下一天同一时刻结束。例：重置时刻 20:00 → 当日 20:00 至次日 20:00 为一个窗口。
type Window struct {
	Start int64 // unix 秒（含）
	End   int64 // unix 秒（不含），同时也是下一次重置时刻
}

// Location 解析限额使用的时区：显式 Timezone > stats_timezone > time.Local。
// 非法 IANA 名回退下一级，绝不静默返回 UTC。
func Location(limit model.ModelCallLimit) *time.Location {
	if tz := limit.Timezone; tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return st.StatsLocation()
}

// WindowAt 计算 now 落在哪个窗口。
func WindowAt(limit model.ModelCallLimit, now time.Time) Window {
	loc := Location(limit)
	local := now.In(loc)

	hour, minute := limit.ResetHour, limit.ResetMinute
	if hour < 0 || hour > 23 {
		hour = 0
	}
	if minute < 0 || minute > 59 {
		minute = 0
	}

	// 当天的重置时刻。
	reset := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, loc)
	if local.Before(reset) {
		// 还没到今天的重置时刻 → 仍在昨天开始的窗口里。
		reset = reset.AddDate(0, 0, -1)
	}
	return Window{Start: reset.Unix(), End: reset.AddDate(0, 0, 1).Unix()}
}

// WindowKey 返回计数存储的 key。窗口起点进 key，滚动窗口自然换 key，无需定时清零。
func WindowKey(limit model.ModelCallLimit, windowStart int64) string {
	return fmt.Sprintf("%s:%d:%d:%s:%d", limit.Scope, limit.GroupID, limit.ChannelID, limit.ModelName, windowStart)
}
