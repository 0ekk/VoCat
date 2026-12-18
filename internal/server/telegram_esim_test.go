package server

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"vocat/internal/device"
	"vocat/internal/store"
)

// telegramESIMTransport answers Bot API calls, records every message and its
// buttons, and serves one file for getFile downloads.
type telegramESIMTransport struct {
	texts     []string
	callbacks []string
	file      []byte
	fileURL   string
}

func (transport *telegramESIMTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	respond := func(body string) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	}
	switch {
	case strings.HasSuffix(request.URL.Path, "/getFile"):
		return respond(`{"ok":true,"result":{"file_id":"photo-large","file_path":"photos/qr.png"}}`)
	case strings.Contains(request.URL.Path, "/file/bot"):
		transport.fileURL = request.URL.String()
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(transport.file))}, nil
	}
	var payload struct {
		Text        string `json:"text"`
		ReplyMarkup struct {
			InlineKeyboard [][]struct {
				CallbackData string `json:"callback_data"`
			} `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
		return nil, err
	}
	transport.texts = append(transport.texts, payload.Text)
	for _, row := range payload.ReplyMarkup.InlineKeyboard {
		for _, button := range row {
			transport.callbacks = append(transport.callbacks, button.CallbackData)
		}
	}
	return respond(`{"ok":true,"result":{}}`)
}

func (transport *telegramESIMTransport) lastText() string {
	if len(transport.texts) == 0 {
		return ""
	}
	return transport.texts[len(transport.texts)-1]
}

// callback returns the newest button whose data ends in ":"+operation.
func (transport *telegramESIMTransport) callback(t *testing.T, operation string) string {
	t.Helper()
	for index := len(transport.callbacks) - 1; index >= 0; index-- {
		if strings.HasSuffix(transport.callbacks[index], ":"+operation) {
			return transport.callbacks[index]
		}
	}
	t.Fatalf("no %q button in %v", operation, transport.callbacks)
	return ""
}

type telegramESIMDevices struct {
	fakeDeviceController
	inventory []device.EsimInventoryEntry
	cached    *device.EsimInfo
	calls     []string
	download  device.EsimDownloadParams
}

func (d *telegramESIMDevices) ESIMInventory(context.Context, string) ([]device.EsimInventoryEntry, error) {
	return d.inventory, nil
}

func (d *telegramESIMDevices) ESIMDisableProfile(_ context.Context, _, iccid, aid string) error {
	d.calls = append(d.calls, "disable "+iccid+" "+aid)
	return nil
}

func (d *telegramESIMDevices) ESIMDeleteProfile(_ context.Context, _, iccid, aid string) (*device.EsimDeleteResult, error) {
	d.calls = append(d.calls, "delete "+iccid+" "+aid)
	return &device.EsimDeleteResult{SpaceDelta: 2048}, nil
}

func (d *telegramESIMDevices) ESIMDownloadProfile(_ context.Context, _ string, params device.EsimDownloadParams, _ func(device.EsimProgress)) (*device.EsimDownloadResult, error) {
	d.calls = append(d.calls, "download")
	d.download = params
	return &device.EsimDownloadResult{ICCID: "8944000000000000003", SpaceDelta: 4096}, nil
}

func (d *telegramESIMDevices) ESIMRenameProfile(_ context.Context, _, iccid, nickname, aid string) error {
	d.calls = append(d.calls, "rename "+iccid+" "+aid+" "+nickname)
	return nil
}

func (d *telegramESIMDevices) CachedESIMInfo(string) (device.EsimInfo, bool) {
	if d.cached == nil {
		return device.EsimInfo{}, false
	}
	return *d.cached, true
}

const (
	telegramTestEnabledICCID  = "8944000000000000001"
	telegramTestDisabledICCID = "8944000000000000002"
)

func newTelegramESIMTestBot(t *testing.T) (*telegramBot, *telegramESIMDevices, *telegramESIMTransport, telegramRuntimeConfig) {
	t.Helper()
	database, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.UpsertDevice(context.Background(), store.Device{ID: "EC20", Name: "EC20", ModemIMEI: "860000000000001", APN: "internet"}); err != nil {
		t.Fatal(err)
	}
	devices := &telegramESIMDevices{
		fakeDeviceController: fakeDeviceController{entry: device.Device{
			ID: "EC20", Discovered: true, LastUpdated: time.Now(),
			Snapshot: &device.Snapshot{Responsive: true, IMEI: "860000000000002", ICCID: telegramTestEnabledICCID, SIMReady: true},
		}},
		inventory: []device.EsimInventoryEntry{{
			Info: device.EsimInfo{EID: "89049032000000000000000000001234", AID: "A0000005591010FFFFFFFF8900000100", Profiles: []device.EsimProfile{
				{ICCID: telegramTestEnabledICCID, Nickname: "Home", State: 1},
				{ICCID: telegramTestDisabledICCID, Name: "Travel", State: 0},
			}},
			Chip: device.EsimChipInfo{HasFreeNvram: true, FreeNvramBytes: 51200},
		}},
	}
	transport := &telegramESIMTransport{}
	bot := &telegramBot{server: &Server{store: database, devices: devices, logger: testLogger()}, client: &http.Client{Transport: transport}}
	// A public literal avoids DNS; RoundTrip intercepts every request.
	config := telegramRuntimeConfig{Token: "123456:test-token", BaseURL: "https://8.8.8.8", ChatID: "1", AdminID: 2}
	return bot, devices, transport, config
}

func telegramTestCallback(data string) *telegramCallbackQuery {
	return &telegramCallbackQuery{Data: data, From: telegramUser{ID: 2}, Message: &telegramMessage{Chat: telegramChat{ID: 1}}}
}

func TestParseTelegramActivationCode(t *testing.T) {
	tests := []struct {
		input     string
		want      device.EsimDownloadParams
		needsCode bool
	}{
		{"LPA:1$rsp.example.com$ABC-123", device.EsimDownloadParams{SMDP: "rsp.example.com", MatchingID: "ABC-123"}, false},
		{"lpa:1$https://rsp.example.com/$ABC", device.EsimDownloadParams{SMDP: "rsp.example.com", MatchingID: "ABC"}, false},
		{"LPA:1$rsp.example.com$$1.2.3$1", device.EsimDownloadParams{SMDP: "rsp.example.com"}, true},
		{"LPA:1$rsp.example.com$ABC$$1  4321 ", device.EsimDownloadParams{SMDP: "rsp.example.com", MatchingID: "ABC", ConfirmationCode: "4321"}, false},
		{"1$rsp.example.com$ABC", device.EsimDownloadParams{SMDP: "rsp.example.com", MatchingID: "ABC"}, false},
	}
	for _, test := range tests {
		got, needsCode, err := parseTelegramActivationCode(test.input)
		if err != nil || got != test.want || needsCode != test.needsCode {
			t.Errorf("parseTelegramActivationCode(%q) = %+v, %t, %v; want %+v, %t", test.input, got, needsCode, err, test.want, test.needsCode)
		}
	}
	for _, invalid := range []string{"", "LPA:2$rsp.example.com$ABC", "LPA:1$rsp.example.com", "LPA:1$$ABC", "rsp.example.com"} {
		if _, _, err := parseTelegramActivationCode(invalid); err == nil {
			t.Errorf("parseTelegramActivationCode(%q) accepted an invalid code", invalid)
		}
	}
}

func telegramTestQRCode(t *testing.T, text string) []byte {
	t.Helper()
	matrix, err := qrcode.NewQRCodeWriter().Encode(text, gozxing.BarcodeFormat_QR_CODE, 300, 300, nil)
	if err != nil {
		t.Fatal(err)
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, matrix); err != nil {
		t.Fatal(err)
	}
	return encoded.Bytes()
}

func TestDecodeTelegramQRCode(t *testing.T) {
	const code = "LPA:1$rsp.example.com$QR-MATCHING-ID"
	if got, err := decodeTelegramQRCode(telegramTestQRCode(t, code)); err != nil || got != code {
		t.Fatalf("decodeTelegramQRCode() = %q, %v", got, err)
	}
	var blank bytes.Buffer
	if err := png.Encode(&blank, image.NewGray(image.Rect(0, 0, 64, 64))); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeTelegramQRCode(blank.Bytes()); err == nil {
		t.Fatal("an image without a QR code was decoded")
	}
	var huge bytes.Buffer
	if err := png.Encode(&huge, image.NewGray(image.Rect(0, 0, 5000, 4000))); err != nil {
		t.Fatal(err)
	}
	if _, err := decodeTelegramQRCode(huge.Bytes()); err == nil || !strings.Contains(err.Error(), "尺寸过大") {
		t.Fatalf("oversized image error = %v", err)
	}
}

func TestTelegramFileBaseURL(t *testing.T) {
	for base, want := range map[string]string{
		"":                                      "https://api.telegram.org/file/bot123456:test-token/photos/a.jpg",
		"https://api.telegram.org/":             "https://api.telegram.org/file/bot123456:test-token/photos/a.jpg",
		"https://proxy.example.com/tg/bot%s/%s": "https://proxy.example.com/tg/file/bot123456:test-token/photos/a.jpg",
	} {
		fileBase, err := telegramFileBaseURL(base)
		if err != nil {
			t.Fatal(err)
		}
		got, err := telegramAPIURL(fileBase, "123456:test-token", "photos/a.jpg")
		if err != nil || got.String() != want {
			t.Errorf("file URL for %q = %v, %v; want %s", base, got, err, want)
		}
	}
	if _, err := telegramFileBaseURL("https://proxy.example.com/api?token=%s&method=%s"); err == nil {
		t.Fatal("a template without the bot path segment was accepted")
	}
}

func TestTelegramESIMMenuOffersStateSpecificActions(t *testing.T) {
	bot, devices, transport, config := newTelegramESIMTestBot(t)
	ctx := context.Background()
	bot.sendESIMProfiles(ctx, config, 1, 2, "EC20")
	menu := transport.lastText()
	for _, expected := range []string{"Home · 已启用", "Travel · 已禁用", "EID …1234", "剩余 50.0 KB"} {
		if !strings.Contains(menu, expected) {
			t.Fatalf("eSIM menu %q lacks %q", menu, expected)
		}
	}
	var operations []string
	for _, data := range transport.callbacks {
		if strings.HasPrefix(data, "es:") {
			operations = append(operations, data[strings.LastIndex(data, ":")+1:])
		}
	}
	if strings.Join(operations, ",") != "disable,rename,enable,rename,delete,download" {
		t.Fatalf("eSIM menu operations = %v", operations)
	}

	// Deleting the enabled profile is refused before any confirmation exists.
	bot.confirmESIMProfileAction(ctx, config, 1, 2, "esim_delete", "EC20", telegramTestEnabledICCID)
	if !strings.Contains(transport.lastText(), "不允许删除已启用") {
		t.Fatalf("enabled-profile delete reply = %q", transport.lastText())
	}
	for _, pending := range bot.pending {
		if !strings.HasPrefix(pending.Kind, "menu_") {
			t.Fatalf("refused delete created confirmation %+v", pending)
		}
	}

	bot.handleCallback(ctx, config, telegramTestCallback(transport.callback(t, "delete")))
	if !strings.Contains(transport.lastText(), "永久删除") || len(devices.calls) != 0 {
		t.Fatalf("delete ran before confirmation: %q %v", transport.lastText(), devices.calls)
	}
	bot.handleCallback(ctx, config, telegramTestCallback(confirmCallback(t, transport)))
	if !strings.Contains(transport.lastText(), "释放空间：2.0 KB") {
		t.Fatalf("delete result = %q", transport.lastText())
	}

	bot.sendESIMProfiles(ctx, config, 1, 2, "EC20")
	bot.handleCallback(ctx, config, telegramTestCallback(transport.callback(t, "disable")))
	bot.handleCallback(ctx, config, telegramTestCallback(confirmCallback(t, transport)))
	want := []string{
		"delete " + telegramTestDisabledICCID + " A0000005591010FFFFFFFF8900000100",
		"disable " + telegramTestEnabledICCID + " A0000005591010FFFFFFFF8900000100",
	}
	if strings.Join(devices.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("device calls = %v, want %v", devices.calls, want)
	}
	if !strings.Contains(transport.lastText(), "Profile 已禁用") {
		t.Fatalf("disable result = %q", transport.lastText())
	}
}

func TestTelegramESIMDownloadFromQRPhotoAndConfirmationCode(t *testing.T) {
	bot, devices, transport, config := newTelegramESIMTestBot(t)
	ctx := context.Background()
	transport.file = telegramTestQRCode(t, "LPA:1$rsp.example.com$QR-MATCH$$1")
	bot.sendESIMProfiles(ctx, config, 1, 2, "EC20")
	bot.handleCallback(ctx, config, telegramTestCallback(transport.callback(t, "download")))
	if state, ok := bot.input(1, 2); !ok || state.Kind != "esim_activation" || state.Download.AIDHex == "" {
		t.Fatalf("download input state = %+v, %t", state, ok)
	}

	photo := &telegramMessage{From: &telegramUser{ID: 2}, Chat: telegramChat{ID: 1}, Photo: []telegramPhotoSize{{FileID: "photo-small"}, {FileID: "photo-large"}}}
	bot.handleInputMessage(ctx, config, photo)
	if transport.fileURL != "https://8.8.8.8/file/bot123456:test-token/photos/qr.png" {
		t.Fatalf("file URL = %q", transport.fileURL)
	}
	if state, ok := bot.input(1, 2); !ok || state.Kind != "esim_confirmation_code" {
		t.Fatalf("QR flagged a confirmation code but state = %+v, %t (%q)", state, ok, transport.lastText())
	}
	bot.handleInputMessage(ctx, config, &telegramMessage{From: &telegramUser{ID: 2}, Chat: telegramChat{ID: 1}, Text: "9876"})
	if _, ok := bot.input(1, 2); ok {
		t.Fatal("input state remained after the confirmation code")
	}
	if !strings.Contains(transport.lastText(), "rsp.example.com") || strings.Contains(transport.lastText(), "9876") || len(devices.calls) != 0 {
		t.Fatalf("download confirmation = %q, calls %v", transport.lastText(), devices.calls)
	}
	bot.handleCallback(ctx, config, telegramTestCallback(confirmCallback(t, transport)))
	want := device.EsimDownloadParams{
		SMDP: "rsp.example.com", MatchingID: "QR-MATCH", ConfirmationCode: "9876",
		AIDHex: "A0000005591010FFFFFFFF8900000100", IMEI: "860000000000002",
	}
	if devices.download != want {
		t.Fatalf("download params = %+v, want %+v", devices.download, want)
	}
	if !strings.Contains(transport.lastText(), "Profile 下载完成") || !strings.Contains(transport.lastText(), "8944000000000000003") {
		t.Fatalf("download result = %q", transport.lastText())
	}
}

func TestTelegramESIMRenameFromMenu(t *testing.T) {
	bot, devices, transport, config := newTelegramESIMTestBot(t)
	ctx := context.Background()
	bot.sendESIMProfiles(ctx, config, 1, 2, "EC20")
	// The newest rename button belongs to the disabled profile.
	bot.handleCallback(ctx, config, telegramTestCallback(transport.callback(t, "rename")))
	state, ok := bot.input(1, 2)
	if !ok || state.Kind != "esim_nickname" || state.TargetICCID != telegramTestDisabledICCID || state.TargetAID == "" {
		t.Fatalf("rename input state = %+v, %t", state, ok)
	}
	message := func(text string) *telegramMessage {
		return &telegramMessage{From: &telegramUser{ID: 2}, Chat: telegramChat{ID: 1}, Text: text}
	}

	bot.handleInputMessage(ctx, config, message(strings.Repeat("名", 65)))
	if _, ok := bot.input(1, 2); !ok || len(devices.calls) != 0 || !strings.Contains(transport.lastText(), "不能超过 64") {
		t.Fatalf("over-long nickname: calls %v, reply %q", devices.calls, transport.lastText())
	}

	bot.handleInputMessage(ctx, config, message("  Travel \n  eSIM "))
	want := "rename " + telegramTestDisabledICCID + " A0000005591010FFFFFFFF8900000100 Travel eSIM"
	if strings.Join(devices.calls, "|") != want {
		t.Fatalf("device calls = %v, want %s", devices.calls, want)
	}
	if _, ok := bot.input(1, 2); ok || !strings.Contains(transport.lastText(), "已改名为「Travel eSIM」") {
		t.Fatalf("rename result = %q (input pending %t)", transport.lastText(), ok)
	}
}

func confirmCallback(t *testing.T, transport *telegramESIMTransport) string {
	t.Helper()
	for index := len(transport.callbacks) - 1; index >= 0; index-- {
		if strings.HasPrefix(transport.callbacks[index], "confirm:") {
			return transport.callbacks[index]
		}
	}
	t.Fatal("no confirmation button")
	return ""
}

func TestTelegramESIMEnableUsesCoordinatedSwitch(t *testing.T) {
	ctx := context.Background()
	database, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.UpsertDevice(ctx, store.Device{ID: "dev1", Name: "dev1", VoWiFiEnabled: true}); err != nil {
		t.Fatal(err)
	}
	wifi := &automationSwitchWiFi{fakeEsimVoWiFiController: fakeEsimVoWiFiController{enabled: true}}
	devices := &automationSwitchDevices{wifi: wifi, fakeDeviceController: fakeDeviceController{
		entry: device.Device{ID: "dev1", Discovered: true, Snapshot: &device.Snapshot{ICCID: "old-card"}},
	}}
	s := &Server{store: database, devices: devices, vowifi: wifi, logger: testLogger()}
	devices.server = s
	bot := &telegramBot{server: s}
	// automationSwitchDevices fails the switch unless VoWiFi maintenance,
	// RF-off and SMS-sync serialization all happened first.
	if _, err := bot.executeESIMSwitch(ctx, telegramPendingAction{DeviceID: "dev1", TargetICCID: "8900000000000000002"}); err != nil {
		t.Fatal(err)
	}
	if !devices.switched || wifi.begin != 1 || wifi.end != 1 {
		t.Fatalf("switch bypassed coordination: devices=%+v wifi=%+v", devices, wifi)
	}
}

func TestTelegramDeviceStatusReportsCachedState(t *testing.T) {
	bot, devices, _, _ := newTelegramESIMTestBot(t)
	devices.cached = &devices.inventory[0].Info
	devices.entry.LastError = "AT port timeout"
	devices.entry.Snapshot.Warnings = []string{"SIM PIN retries low"}
	bot.server.smsStorage = map[string]device.SMSStorageUsage{"EC20": {SM: device.SMSStorageArea{Used: 3, Total: 50}}}
	stored, err := bot.server.store.Device(context.Background(), "EC20")
	if err != nil {
		t.Fatal(err)
	}
	block := bot.deviceStatusBlock(context.Background(), stored)
	for _, expected := range []string{
		"设备：在线 · AT · 异常", "设备错误：AT port timeout", "eSIM：EID …1234 · 当前 Home · 共 2 个 Profile",
		"短信存储：SIM 3/50", "APN：internet", "提示：SIM PIN retries low", "更新于：",
	} {
		if !strings.Contains(block, expected) {
			t.Fatalf("status block lacks %q:\n%s", expected, block)
		}
	}
	if strings.Contains(block, "蜂窝数据") {
		t.Fatal("cellular data was reported while developer mode is off")
	}
}

func TestJoinTelegramChunksKeepsBlocksWhole(t *testing.T) {
	blocks := []string{strings.Repeat("a", 6), strings.Repeat("b", 6), strings.Repeat("c", 20)}
	got := joinTelegramChunks(blocks, 14)
	if len(got) != 2 || got[0] != "aaaaaa\n\nbbbbbb" || got[1] != blocks[2] {
		t.Fatalf("joinTelegramChunks() = %q", got)
	}
}
