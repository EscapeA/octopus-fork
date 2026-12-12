package model

import "time"

// ModelCallLimit 是一行「调用次数限额」配置。两层限额共用这一张表，用 Scope 区分：
//
//   - ScopeChannel：渠道 × 模型（GroupID 恒为 0）。达额后该模型在该渠道上不再参与选路，
//     渠道的其他模型照常可用。
//   - ScopeGroup：分组 × 渠道 × 模型（GroupID 必须 >0）。达额后把对应的分组项
//     group_items.enabled 置 false（即分组卡片上的启用开关），分组内其他行不受影响。
//
// ModelName 为空表示该渠道/分组下所有模型共用一份计数（按行聚合）。
// DailyLimit <= 0 视为未启用。每日重置时刻由 ResetHour/ResetMinute 决定，时区取
// Timezone（IANA 名），为空时跟随 stats_timezone（再回退 time.Local）。
type ModelCallLimit struct {
	ID         int    `json:"id" gorm:"primaryKey"`
	Scope      string `json:"scope" gorm:"not null;size:16;uniqueIndex:idx_model_call_limit_target,priority:1"`
	GroupID    int    `json:"group_id" gorm:"not null;default:0;uniqueIndex:idx_model_call_limit_target,priority:2"`
	ChannelID  int    `json:"channel_id" gorm:"not null;default:0;uniqueIndex:idx_model_call_limit_target,priority:3"`
	ModelName  string `json:"model_name" gorm:"not null;default:'';size:191;uniqueIndex:idx_model_call_limit_target,priority:4"`
	DailyLimit int    `json:"daily_limit" gorm:"not null;default:0"`
	ResetHour  int    `json:"reset_hour" gorm:"not null;default:0"`
	ResetMinute int   `json:"reset_minute" gorm:"not null;default:0"`
	Timezone   string `json:"timezone" gorm:"not null;default:'';size:64"`
	Note       string `json:"note" gorm:"not null;default:'';size:255"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Scope 取值。
const (
	ModelCallLimitScopeChannel = "channel"
	ModelCallLimitScopeGroup   = "group"
)

// IsChannelScope 报告该限额是否作用于「渠道 × 模型」层。
func (l ModelCallLimit) IsChannelScope() bool {
	return l.Scope == ModelCallLimitScopeChannel
}

// IsGroupScope 报告该限额是否作用于「分组 × 渠道 × 模型」层。
func (l ModelCallLimit) IsGroupScope() bool {
	return l.Scope == ModelCallLimitScopeGroup && l.GroupID > 0
}

// Enabled 报告限额是否已启用（上限 > 0 且目标有效）。
func (l ModelCallLimit) Enabled() bool {
	if l.DailyLimit <= 0 || l.ChannelID <= 0 {
		return false
	}
	if l.Scope == ModelCallLimitScopeGroup && l.GroupID <= 0 {
		return false
	}
	return l.Scope == ModelCallLimitScopeChannel || l.Scope == ModelCallLimitScopeGroup
}

// ModelCallLimitView 是列表接口返回的一行：配置 + 当前窗口的实时计数。
type ModelCallLimitView struct {
	ModelCallLimit
	Used          int    `json:"used"`
	Remaining     int    `json:"remaining"`
	WindowStart   int64  `json:"window_start"`
	WindowEnd     int64  `json:"window_end"`
	NextResetAt   int64  `json:"next_reset_at"`
	ChannelName   string `json:"channel_name,omitempty"`
	GroupName     string `json:"group_name,omitempty"`
	Exceeded      bool   `json:"exceeded"`
	AutoDisabledAt *int64 `json:"auto_disabled_at,omitempty"`
}

// ModelCallLimitUpsertRequest 是创建/更新限额的请求体。
type ModelCallLimitUpsertRequest struct {
	ID         int    `json:"id,omitempty"`
	Scope      string `json:"scope" binding:"required"`
	GroupID    int    `json:"group_id,omitempty"`
	ChannelID  int    `json:"channel_id" binding:"required"`
	ModelName  string `json:"model_name,omitempty"`
	DailyLimit int    `json:"daily_limit"`
	ResetHour  *int   `json:"reset_hour,omitempty"`
	ResetMinute *int  `json:"reset_minute,omitempty"`
	Timezone   *string `json:"timezone,omitempty"`
	Note       *string `json:"note,omitempty"`
}
