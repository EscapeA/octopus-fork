package task

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/lingyuins/octopus/internal/db"
	"github.com/lingyuins/octopus/internal/helper"
	"github.com/lingyuins/octopus/internal/model"
	ch "github.com/lingyuins/octopus/internal/op/channel"
	"github.com/lingyuins/octopus/internal/op/notification"
	"github.com/lingyuins/octopus/internal/op/stats"
	"github.com/lingyuins/octopus/internal/utils/log"
)

const TaskChannelSpendLimit = "channel_spend_limit"

// EnforceChannelSpendLimits 扫描配置了消费额度的渠道，累计消费（stats_channels 的
// input_cost+output_cost）达到额度即自动禁用并发送通知。
//
// 口径：累计总消费（历史至今，与渠道卡片「总成本」同一个数，2 分钟落库、重启不丢）。
// 去重：达额自动禁用后写入 spend_limit_auto_disabled_at；只要该标记非空就不再重复处理，
// 用户在界面重新启用或修改额度会清空该标记，从而可再次触发。
func EnforceChannelSpendLimits() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 仅扫描已启用且配置了额度的渠道（已禁用的无需处理）。
	var channels []model.Channel
	if err := db.GetDB().WithContext(ctx).
		Where("enabled = ? AND spend_limit > 0", true).
		Find(&channels).Error; err != nil {
		log.Errorf("channel spend limit: failed to query channels: %v", err)
		return
	}
	if len(channels) == 0 {
		return
	}

	// 预加载通知渠道（仅当有待处理渠道且配了 notif_channel_id 时才加载）。
	var notifChannels map[int]*model.AlertNotifChannel
	for _, c := range channels {
		if c.NotifChannelID != nil && *c.NotifChannelID > 0 {
			notifChannels = loadNotifChannels(ctx)
			break
		}
	}

	for _, channel := range channels {
		// 已达到自动禁用标记的不再重复处理（等用户重新启用/改额度后再触发）。
		if channel.SpendLimitAutoDisabledAt != nil {
			continue
		}
		spent := stats.ChannelGet(channel.ID)
		totalCost := spent.InputCost + spent.OutputCost
		if channel.SpendLimit <= 0 || totalCost < channel.SpendLimit {
			continue
		}
		disableChannelForSpendLimit(ctx, channel, totalCost, notifChannels)
	}
}

func disableChannelForSpendLimit(ctx context.Context, channel model.Channel, totalCost float64, notifChannels map[int]*model.AlertNotifChannel) {
	now := time.Now()
	// 先禁用（直接写库 + 刷缓存），成功后再通知，避免通知先发而禁用失败导致下轮重复通知。
	// 这里直接更新 enabled + spend_limit_auto_disabled_at：不能用 ch.Enabled()，
	// 那是"手动启用/禁用"语义（会在 enabled=true 时清空标记），且不想走插件事件产生噪音。
	if err := db.GetDB().WithContext(ctx).Model(&model.Channel{}).Where("id = ?", channel.ID).
		Updates(map[string]any{"enabled": false, "spend_limit_auto_disabled_at": now}).Error; err != nil {
		log.Errorf("channel spend limit: failed to disable channel %d (%s): %v (will retry next cycle)", channel.ID, channel.Name, err)
		return
	}
	if err := ch.RefreshCacheByID(channel.ID, ctx); err != nil {
		log.Warnf("channel spend limit: channel %d disabled but cache refresh failed: %v", channel.ID, err)
	}
	log.Infof("channel spend limit: disabled channel %d (%s), spent=%.4f limit=%.4f", channel.ID, channel.Name, totalCost, channel.SpendLimit)

	// 通知（失败不影响禁用结果）。
	sendChannelSpendLimitNotification(ctx, channel, totalCost, notifChannels)
}

func sendChannelSpendLimitNotification(ctx context.Context, channel model.Channel, totalCost float64, notifChannels map[int]*model.AlertNotifChannel) {
	// 外部投递：仅当渠道配置了通知渠道时发送。
	deliveryStatus := "skipped"
	deliveryDetail := "notification channel not configured"
	if channel.NotifChannelID != nil && *channel.NotifChannelID > 0 {
		deliveryStatus, deliveryDetail = sendChannelSpendLimitExternalNotification(channel, totalCost, *channel.NotifChannelID, notifChannels)
	}
	createChannelSpendLimitNotification(ctx, channel, totalCost, deliveryStatus, deliveryDetail)
}

func sendChannelSpendLimitExternalNotification(channel model.Channel, totalCost float64, notifChannelID int, notifChannels map[int]*model.AlertNotifChannel) (string, string) {
	notifCh, ok := notifChannels[notifChannelID]
	if !ok || notifCh == nil {
		log.Warnf("channel spend limit: channel %d references notif_channel_id=%d which was not found; notification skipped", channel.ID, notifChannelID)
		return "skipped", "notification channel not found"
	}
	title, message := buildChannelSpendLimitMessage(channel, totalCost)
	if err := helper.SendNotificationMessage(notifCh, title, message); err != nil {
		log.Warnf("channel spend limit: failed to send notification for channel %d (%s): %v", channel.ID, channel.Name, err)
		return "failed", err.Error()
	}
	return "sent", fmt.Sprintf("%s (%s)", notifCh.Name, notifCh.Type)
}

func createChannelSpendLimitNotification(ctx context.Context, channel model.Channel, totalCost float64, deliveryStatus, deliveryDetail string) {
	metadata, _ := json.Marshal(map[string]any{
		"channel_id":      channel.ID,
		"channel_name":    channel.Name,
		"spent":           totalCost,
		"spend_limit":     channel.SpendLimit,
		"delivery_status": deliveryStatus,
		"delivery_detail": deliveryDetail,
	})
	n := &model.Notification{
		Type:         model.NotificationTypeSpendLimit,
		Severity:     model.NotificationSeverityWarning,
		Source:       "channel",
		SourceID:     fmt.Sprintf("%d", channel.ID),
		DedupeKey:    fmt.Sprintf("channel_spend_limit:%d:%d", channel.ID, time.Now().UnixMilli()),
		MetadataJSON: string(metadata),
		Link:         "channel",
	}
	spentStr := fmt.Sprintf("%.2f", totalCost)
	limitStr := fmt.Sprintf("%.2f", channel.SpendLimit)
	notification.SetMessage(n, notification.KeyChannelSpendLimit, notification.KeyChannelSpendLimit,
		map[string]any{"name": channel.Name},
		map[string]any{"name": channel.Name, "id": channel.ID, "spent": spentStr, "limit": limitStr},
		[]any{channel.Name},
		[]any{channel.Name, channel.ID, spentStr, limitStr},
	)
	if err := notification.Create(ctx, n); err != nil {
		log.Warnf("notification: failed to create channel spend limit notification for channel %d: %v", channel.ID, err)
	}
}

func buildChannelSpendLimitMessage(channel model.Channel, totalCost float64) (title, message string) {
	language := resolveChannelExpireLanguage()
	spentStr := fmt.Sprintf("%.2f", totalCost)
	limitStr := fmt.Sprintf("%.2f", channel.SpendLimit)
	switch language {
	case "zh-Hans":
		title = "渠道消费额度已达上限"
		message = fmt.Sprintf("渠道 \"%s\" (ID: %d) 累计消费 %s 元，已达到额度上限 %s 元，已被自动禁用。", channel.Name, channel.ID, spentStr, limitStr)
	case "zh-Hant":
		title = "渠道消費額度已達上限"
		message = fmt.Sprintf("渠道 \"%s\" (ID: %d) 累計消費 %s 元，已達到額度上限 %s 元，已被自動禁用。", channel.Name, channel.ID, spentStr, limitStr)
	default:
		title = "Channel spend limit reached"
		message = fmt.Sprintf("Channel \"%s\" (ID: %d) has spent %s, reaching its limit of %s, and has been automatically disabled.", channel.Name, channel.ID, spentStr, limitStr)
	}
	return title, message
}
