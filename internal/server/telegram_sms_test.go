package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"vocat/internal/store"
)

func TestTelegramSMSListPagesNewestFirst(t *testing.T) {
	bot, _, transport, config := newTelegramESIMTestBot(t)
	ctx := context.Background()
	// m1 is the oldest message but is stored last, as a late modem sync does,
	// so it has the highest ID and must still appear on the last page.
	for _, index := range []int{2, 3, 4, 5, 6, 7, 1} {
		message := store.SMSMessage{
			MessageID: fmt.Sprintf("m%d", index), DeviceID: "EC20", ModemIMEI: "860000000000002",
			ICCID: telegramTestEnabledICCID, Peer: "10086", Direction: "inbound",
			Body: fmt.Sprintf("message m%d", index), Timestamp: time.Unix(1_700_000_000+int64(index)*60, 0),
		}
		if index == 7 {
			message.Direction, message.Peer = "outbound", "+447700900123"
		}
		if _, err := bot.server.store.SaveSMSMessage(ctx, message); err != nil {
			t.Fatal(err)
		}
	}

	bot.dispatchDeviceChoice(ctx, config, 1, 2, "EC20", "sms_list")
	first := transport.lastText()
	for _, expected := range []string{"短信（最新在前）", "📤 发往 +447700900123", "message m7", "📥 来自 10086 · 未读", "message m3", "ICCID …0001"} {
		if !strings.Contains(first, expected) {
			t.Fatalf("first page %q lacks %q", first, expected)
		}
	}
	if strings.Contains(first, "message m2") || strings.Index(first, "message m7") > strings.Index(first, "message m3") {
		t.Fatalf("first page is not the five newest, newest first: %q", first)
	}

	older := transport.callback(t, "older")
	shown := len(transport.callbacks)
	bot.handleCallback(ctx, config, telegramTestCallback(older))
	second := transport.lastText()
	if !strings.Contains(second, "更早的短信") || !strings.Contains(second, "message m2") ||
		!strings.Contains(second, "message m1") || strings.Contains(second, "message m3") {
		t.Fatalf("second page = %q", second)
	}
	for _, data := range transport.callbacks[shown:] {
		if strings.HasSuffix(data, ":older") {
			t.Fatalf("last page offers another older page: %v", transport.callbacks[shown:])
		}
	}
}
