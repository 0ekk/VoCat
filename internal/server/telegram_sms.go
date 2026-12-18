package server

import (
	"context"
	"strings"
	"time"

	"vocat/internal/smsdecode"
	"vocat/internal/store"
)

const (
	telegramSMSPageSize = 5
	// Five bodies of this length stay under Telegram's 4096 UTF-16 unit limit
	// even when every character is an emoji that counts twice.
	telegramSMSBodyRunes = 300
)

// sendSMSList shows one page of a device's stored SMS history, newest first,
// from the same hardware-keyed history as the web UI. The "older" button
// carries the last message shown as a keyset position: a message synced late
// from modem storage has a higher ID than newer ones, so an ID-only cursor
// would skip it. Viewing the list does not mark messages read.
func (bot *telegramBot) sendSMSList(ctx context.Context, config telegramRuntimeConfig, chatID, adminID int64, deviceID string, olderThan store.SMSPosition) {
	if _, err := bot.server.store.Device(ctx, deviceID); err != nil {
		bot.sendText(ctx, config, chatID, "读取设备失败："+err.Error(), bot.homeKeyboard())
		return
	}
	filter := bot.server.smsStoreFilter(ctx, deviceID, "")
	filter.OlderThan = olderThan
	filter.Limit = telegramSMSPageSize + 1
	messages, err := bot.server.store.ListSMSMessages(ctx, filter)
	if err != nil {
		bot.sendText(ctx, config, chatID, "读取短信失败："+err.Error(), bot.homeKeyboard())
		return
	}
	more := len(messages) > telegramSMSPageSize
	if more {
		messages = messages[:telegramSMSPageSize]
	}
	blocks := []string{"💬 " + deviceID + " · 短信（最新在前）"}
	if olderThan.ID > 0 {
		blocks[0] = "💬 " + deviceID + " · 更早的短信"
	}
	if len(messages) == 0 {
		blocks = append(blocks, "没有短信记录。")
	}
	for _, message := range messages {
		blocks = append(blocks, telegramSMSBlock(message))
	}
	deviceToken, err := bot.putPending(telegramPendingAction{
		Kind: "menu_device", DeviceID: deviceID, ChatID: chatID, AdminID: adminID, CreatedAt: time.Now(),
	})
	if err != nil {
		bot.sendText(ctx, config, chatID, "创建短信菜单失败："+err.Error(), bot.homeKeyboard())
		return
	}
	var rows [][]map[string]string
	if more {
		last := messages[len(messages)-1]
		pageToken, err := bot.putPending(telegramPendingAction{
			Kind: "menu_sms_page", DeviceID: deviceID, SMSBefore: store.SMSPosition{Time: last.Timestamp, ID: last.ID},
			ChatID: chatID, AdminID: adminID, CreatedAt: time.Now(),
		})
		if err == nil {
			rows = append(rows, []map[string]string{telegramButton("⏬ 更早的短信", "sl:"+pageToken+":older")})
		}
	}
	rows = append(rows, []map[string]string{
		telegramButton("✉️ 发送短信", "d:"+deviceToken+":sms"),
		telegramButton("⬅️ 设备功能", "d:"+deviceToken+":menu"),
	})
	bot.sendMenuText(ctx, config, chatID, strings.Join(blocks, "\n\n"), telegramKeyboard(rows...))
}

func telegramSMSBlock(message store.SMSMessage) string {
	header := "📥 来自 " + message.Peer
	if message.Direction == "outbound" {
		header = "📤 发往 " + message.Peer
		switch message.DeliveryState {
		case "delivered":
			header += " · 已送达"
		case "failed":
			header += " · 发送失败"
		}
	} else if !message.Read {
		header += " · 未读"
	}
	header += "\n" + message.Timestamp.Local().Format("2006-01-02 15:04")
	if message.LocalPhone != "" {
		header += " · 本机 " + message.LocalPhone
	} else if message.ICCID != "" {
		header += " · ICCID …" + tailDigits(message.ICCID, 4)
	}
	body := strings.TrimSpace(smsdecode.Preview(message.Body))
	if body == "" {
		body = "（无文本内容）"
	}
	return header + "\n" + truncateTelegramText(body, telegramSMSBodyRunes)
}
