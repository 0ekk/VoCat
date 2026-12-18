package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // Telegram re-encodes every photo as JPEG.
	_ "image/png"  // QR screenshots sent as files are usually PNG.
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"

	"vocat/internal/device"
)

const (
	telegramESIMReadTimeout     = 30 * time.Second
	telegramESIMChangeTimeout   = 2 * time.Minute
	telegramESIMDownloadTimeout = 5 * time.Minute
	telegramMaxImageBytes       = 10 << 20
	telegramMaxImagePixels      = 16 << 20
	// SGP.22 limits a profile nickname to 64 characters.
	telegramESIMNicknameRunes = 64
)

// esimCacheReader is implemented by device managers that keep the last
// profile list read from each eUICC.
type esimCacheReader interface {
	CachedESIMInfo(string) (device.EsimInfo, bool)
}

func (bot *telegramBot) sendESIMProfiles(ctx context.Context, config telegramRuntimeConfig, chatID, adminID int64, deviceID string) {
	if deviceID == "" {
		bot.sendText(ctx, config, chatID, "用法：/esim <设备ID>", nil)
		return
	}
	_, _, physicalID, err := bot.device(deviceID)
	if err != nil {
		bot.sendText(ctx, config, chatID, "读取 eSIM 失败："+err.Error(), nil)
		return
	}
	readContext, cancel := context.WithTimeout(ctx, telegramESIMReadTimeout)
	defer cancel()
	inventory, err := bot.server.devices.ESIMInventory(readContext, physicalID)
	if err != nil {
		bot.sendText(ctx, config, chatID, "读取 eSIM 失败："+err.Error(), nil)
		return
	}
	if len(inventory) == 0 {
		bot.sendText(ctx, config, chatID, "该设备没有可用的 eUICC/Profile。", nil)
		return
	}
	menuToken := func(iccid, aid string) string {
		token, err := bot.putPending(telegramPendingAction{
			Kind: "menu_esim_profile", DeviceID: deviceID, TargetICCID: iccid, TargetAID: aid,
			ChatID: chatID, AdminID: adminID, CreatedAt: time.Now(),
		})
		if err != nil {
			return ""
		}
		return token
	}
	lines := []string{"📲 " + deviceID + " · eSIM"}
	rows := make([][]map[string]string, 0)
	for index, entry := range inventory {
		group := entry.Info
		header := fmt.Sprintf("\neUICC #%d · EID …%s", index+1, tailDigits(firstNonEmpty(group.EID, entry.Chip.EID), 4))
		if entry.Chip.HasFreeNvram {
			header += " · 剩余 " + formatTelegramKB(int64(entry.Chip.FreeNvramBytes))
		}
		lines = append(lines, header)
		if len(group.Profiles) == 0 {
			lines = append(lines, "（暂无 Profile）")
		}
		for _, profile := range group.Profiles {
			name := telegramESIMProfileName(profile)
			state := map[bool]string{true: "已启用", false: "已禁用"}[profile.State == 1]
			lines = append(lines, fmt.Sprintf("• %s · %s\n  %s", name, state, profile.ICCID))
			token := menuToken(profile.ICCID, group.AID)
			if token == "" {
				continue
			}
			short := "…" + tailDigits(profile.ICCID, 4)
			label := name + " · " + short
			rename := telegramButton("✏️ 改名 "+short, "es:"+token+":rename")
			if profile.State == 1 {
				rows = append(rows,
					[]map[string]string{telegramButton(truncateTelegramButton("⛔ 禁用 "+label), "es:"+token+":disable")},
					[]map[string]string{rename},
				)
				continue
			}
			rows = append(rows,
				[]map[string]string{telegramButton(truncateTelegramButton("✅ 启用 "+label), "es:"+token+":enable")},
				[]map[string]string{rename, telegramButton("🗑 删除 "+short, "es:"+token+":delete")},
			)
		}
		if token := menuToken("", group.AID); token != "" {
			label := "⬇️ 下载新 Profile"
			if len(inventory) > 1 {
				label += fmt.Sprintf("（eUICC #%d）", index+1)
			}
			rows = append(rows, []map[string]string{telegramButton(label, "es:"+token+":download")})
		}
	}
	rows = append(rows, []map[string]string{
		telegramButton("⬅️ 设备列表", "menu:devices"),
		telegramButton("🏠 主菜单", "menu:home"),
	})
	bot.sendMenuText(ctx, config, chatID, strings.Join(lines, "\n"), telegramKeyboard(rows...))
}

func (bot *telegramBot) dispatchESIMMenu(ctx context.Context, config telegramRuntimeConfig, chatID, adminID int64, action telegramPendingAction, operation string) {
	switch operation {
	case "enable":
		bot.confirmESIMProfileAction(ctx, config, chatID, adminID, "esim_switch", action.DeviceID, action.TargetICCID)
	case "disable":
		bot.confirmESIMProfileAction(ctx, config, chatID, adminID, "esim_disable", action.DeviceID, action.TargetICCID)
	case "delete":
		bot.confirmESIMProfileAction(ctx, config, chatID, adminID, "esim_delete", action.DeviceID, action.TargetICCID)
	case "rename":
		bot.promptInput(ctx, config, telegramInputState{
			Kind: "esim_nickname", DeviceID: action.DeviceID, ChatID: chatID, AdminID: adminID,
			TargetICCID: action.TargetICCID, TargetAID: action.TargetAID,
		}, fmt.Sprintf("请输入 Profile 的新名称（最多 %d 个字符）：\nICCID %s", telegramESIMNicknameRunes, action.TargetICCID))
	case "download":
		bot.promptInput(ctx, config, telegramInputState{
			Kind: "esim_activation", DeviceID: action.DeviceID, ChatID: chatID, AdminID: adminID,
			Download: device.EsimDownloadParams{AIDHex: action.TargetAID},
		}, "请发送 eSIM 激活码（LPA:1$SM-DP+地址$MatchingID），或直接发送二维码图片。\n如果运营商提供了确认码，可以空一格附在激活码后，或写在图片说明里。")
	default:
		bot.sendExpiredMenu(ctx, config, chatID)
	}
}

// confirmESIMProfileAction re-reads the eUICC so the confirmation reflects the
// profile's current state; kind is esim_switch, esim_disable or esim_delete.
func (bot *telegramBot) confirmESIMProfileAction(ctx context.Context, config telegramRuntimeConfig, chatID, adminID int64, kind, deviceID, iccid string) {
	_, _, physicalID, err := bot.device(deviceID)
	if err != nil {
		bot.sendText(ctx, config, chatID, "无法操作 Profile："+err.Error(), nil)
		return
	}
	readContext, cancel := context.WithTimeout(ctx, telegramESIMReadTimeout)
	defer cancel()
	inventory, err := bot.server.devices.ESIMInventory(readContext, physicalID)
	if err != nil {
		bot.sendText(ctx, config, chatID, "无法读取 Profile："+err.Error(), nil)
		return
	}
	var target *device.EsimProfile
	var targetAID string
	for _, entry := range inventory {
		for index := range entry.Info.Profiles {
			if iccid != "" && entry.Info.Profiles[index].ICCID == iccid {
				target, targetAID = &entry.Info.Profiles[index], entry.Info.AID
			}
		}
	}
	if target == nil {
		bot.sendText(ctx, config, chatID, "目标 ICCID 不在该设备已安装 Profile 中。", nil)
		return
	}
	name := telegramESIMProfileName(*target)
	var refusal, text string
	switch kind {
	case "esim_switch":
		if target.State == 1 {
			refusal = "目标 Profile 已经处于启用状态。"
		}
		text = fmt.Sprintf("确认将设备 %s 切换到：\n%s\nICCID %s？\n\n当前 Profile 会被禁用；切换后按目标 Profile 保存的策略恢复 VoWiFi、飞行模式和 APN，蜂窝数据保持关闭。", deviceID, name, target.ICCID)
	case "esim_disable":
		if target.State != 1 {
			refusal = "该 Profile 当前未启用。"
		}
		text = fmt.Sprintf("确认禁用设备 %s 上的 Profile：\n%s\nICCID %s？\n\n禁用后模块没有可用的 SIM，蜂窝、短信和 VoWiFi 都会中断，直到重新启用某个 Profile。", deviceID, name, target.ICCID)
	case "esim_delete":
		if target.State == 1 {
			refusal = "eUICC 不允许删除已启用的 Profile，请先禁用它或切换到其他 Profile。"
		}
		text = fmt.Sprintf("⚠️ 确认永久删除设备 %s 上的 Profile：\n%s\nICCID %s？\n\n删除不可撤销，多数运营商不允许重新下载同一个 Profile。", deviceID, name, target.ICCID)
	default:
		return
	}
	if refusal != "" {
		bot.sendText(ctx, config, chatID, refusal, bot.homeKeyboard())
		return
	}
	bot.askConfirmation(ctx, config, telegramPendingAction{
		Kind: kind, DeviceID: deviceID, ChatID: chatID, AdminID: adminID,
		CreatedAt: time.Now(), TargetAID: targetAID, TargetICCID: target.ICCID,
	}, text)
}

func (bot *telegramBot) executeESIMSwitch(ctx context.Context, action telegramPendingAction) (string, error) {
	operationContext, cancel := context.WithTimeout(ctx, telegramESIMChangeTimeout)
	defer cancel()
	// Same coordinated transition as the web UI and MCP: VoWiFi maintenance,
	// RF-off, SMS-sync serialization and the target card's saved policy.
	if err := bot.server.SwitchESIMProfile(operationContext, action.DeviceID, action.TargetICCID, action.TargetAID); err != nil {
		return "", err
	}
	return "Profile 切换成功，模块恢复后已校验当前 ICCID：" + action.TargetICCID, nil
}

func (bot *telegramBot) executeESIMDisable(ctx context.Context, action telegramPendingAction) (string, error) {
	_, _, physicalID, err := bot.device(action.DeviceID)
	if err != nil {
		return "", err
	}
	operationContext, cancel := context.WithTimeout(ctx, telegramESIMChangeTimeout)
	defer cancel()
	// TODO(tech-debt): docs/plans/2026-12-18-telegram-esim-management.md — like
	// the HTTP disable action, this does not quiesce VoWiFi or the cellular
	// data runtime before the active profile disappears.
	if err := bot.server.devices.ESIMDisableProfile(operationContext, physicalID, action.TargetICCID, action.TargetAID); err != nil {
		return "", err
	}
	return "Profile 已禁用：" + action.TargetICCID + "\n模块正在刷新 SIM，可能需要数十秒才能恢复。", nil
}

func (bot *telegramBot) executeESIMDelete(ctx context.Context, action telegramPendingAction) (string, error) {
	_, _, physicalID, err := bot.device(action.DeviceID)
	if err != nil {
		return "", err
	}
	operationContext, cancel := context.WithTimeout(ctx, telegramESIMChangeTimeout)
	defer cancel()
	result, err := bot.server.devices.ESIMDeleteProfile(operationContext, physicalID, action.TargetICCID, action.TargetAID)
	if err != nil {
		return "", err
	}
	lines := []string{"Profile 已删除：" + action.TargetICCID}
	if result != nil && result.SpaceDelta > 0 {
		lines = append(lines, "释放空间："+formatTelegramKB(result.SpaceDelta))
	}
	if result != nil && result.Warning != "" {
		lines = append(lines, "⚠️ "+result.Warning)
	}
	return strings.Join(lines, "\n"), nil
}

// handleESIMNicknameInput renames the profile right away: a nickname is
// reversible and only labels the profile, so it needs no confirmation step.
func (bot *telegramBot) handleESIMNicknameInput(ctx context.Context, config telegramRuntimeConfig, message *telegramMessage, state telegramInputState, value string) {
	nickname := strings.Join(strings.Fields(value), " ")
	if utf8.RuneCountInString(nickname) > telegramESIMNicknameRunes {
		bot.sendText(ctx, config, message.Chat.ID, fmt.Sprintf("名称不能超过 %d 个字符，请重新输入：", telegramESIMNicknameRunes), telegramCancelInputKeyboard())
		return
	}
	bot.clearInput(message.Chat.ID, message.From.ID)
	action := telegramPendingAction{
		Kind: "esim_rename", DeviceID: state.DeviceID, Argument: nickname,
		TargetICCID: state.TargetICCID, TargetAID: state.TargetAID,
		ChatID: message.Chat.ID, AdminID: message.From.ID, CreatedAt: time.Now(),
	}
	result, err := bot.executeESIMRename(ctx, action)
	bot.finishAction(ctx, config, action, "telegram.esim.rename", result, err)
}

func (bot *telegramBot) executeESIMRename(ctx context.Context, action telegramPendingAction) (string, error) {
	_, _, physicalID, err := bot.device(action.DeviceID)
	if err != nil {
		return "", err
	}
	operationContext, cancel := context.WithTimeout(ctx, telegramESIMChangeTimeout)
	defer cancel()
	if err := bot.server.devices.ESIMRenameProfile(operationContext, physicalID, action.TargetICCID, action.Argument, action.TargetAID); err != nil {
		return "", err
	}
	return fmt.Sprintf("Profile 已改名为「%s」：%s", action.Argument, action.TargetICCID), nil
}

// handleESIMActivationInput accepts an activation code typed as text or
// carried by a QR image, whose caption is then the confirmation code.
func (bot *telegramBot) handleESIMActivationInput(ctx context.Context, config telegramRuntimeConfig, message *telegramMessage, state telegramInputState) {
	input := message.Text
	if fileID := telegramImageFileID(message); fileID != "" {
		data, err := bot.downloadFile(ctx, config, fileID, telegramMaxImageBytes)
		if err == nil {
			input, err = decodeTelegramQRCode(data)
		}
		if err != nil {
			bot.sendText(ctx, config, message.Chat.ID, "无法识别二维码："+err.Error()+"\n请发送更清晰的二维码图片，或直接粘贴激活码。", telegramCancelInputKeyboard())
			return
		}
		input += " " + message.Caption
	}
	params, needsCode, err := parseTelegramActivationCode(input)
	if err != nil {
		bot.sendText(ctx, config, message.Chat.ID, "激活码无效："+err.Error()+"\n请重新发送激活码或二维码图片。", telegramCancelInputKeyboard())
		return
	}
	params.AIDHex = state.Download.AIDHex
	if needsCode {
		state.Kind = "esim_confirmation_code"
		state.Download = params
		bot.setInput(state)
		bot.sendText(ctx, config, message.Chat.ID, "该激活码要求确认码，请输入运营商提供的确认码：", telegramCancelInputKeyboard())
		return
	}
	bot.clearInput(message.Chat.ID, message.From.ID)
	bot.confirmESIMDownload(ctx, config, message.Chat.ID, message.From.ID, state.DeviceID, params)
}

func (bot *telegramBot) confirmESIMDownload(ctx context.Context, config telegramRuntimeConfig, chatID, adminID int64, deviceID string, params device.EsimDownloadParams) {
	if _, _, _, err := bot.device(deviceID); err != nil {
		bot.sendText(ctx, config, chatID, "无法下载："+err.Error(), bot.homeKeyboard())
		return
	}
	confirmation := map[bool]string{true: "已提供", false: "无"}[params.ConfirmationCode != ""]
	bot.askConfirmation(ctx, config, telegramPendingAction{
		Kind: "esim_download", DeviceID: deviceID, ChatID: chatID, AdminID: adminID,
		CreatedAt: time.Now(), Download: params,
	}, fmt.Sprintf("确认在设备 %s 上下载 eSIM Profile？\nSM-DP+：%s\nMatching ID：%s\n确认码：%s\n\n下载会占用 eUICC 存储空间，不会切换当前 Profile。",
		deviceID, params.SMDP, firstNonEmpty(params.MatchingID, "（空）"), confirmation))
}

func (bot *telegramBot) executeESIMDownload(ctx context.Context, action telegramPendingAction) (string, error) {
	stored, entry, physicalID, err := bot.device(action.DeviceID)
	if err != nil {
		return "", err
	}
	params := action.Download
	params.IMEI = stored.ModemIMEI
	if entry.Snapshot != nil {
		params.IMEI = firstNonEmpty(entry.Snapshot.IMEI, stored.ModemIMEI)
	}
	operationContext, cancel := context.WithTimeout(ctx, telegramESIMDownloadTimeout)
	defer cancel()
	result, err := bot.server.devices.ESIMDownloadProfile(operationContext, physicalID, params, nil)
	if err != nil {
		if code := device.ESIMDownloadErrorCode(err); code != "" {
			return "", fmt.Errorf("%w（%s）", err, code)
		}
		return "", err
	}
	lines := []string{"Profile 下载完成，当前 Profile 未改变。"}
	if result != nil {
		if result.ICCID != "" {
			lines = append(lines, "ICCID："+result.ICCID)
		}
		if result.SpaceDelta > 0 {
			lines = append(lines, "占用空间："+formatTelegramKB(result.SpaceDelta))
		}
		if result.Warning != "" {
			lines = append(lines, "⚠️ "+result.Warning)
		}
	}
	lines = append(lines, "如需使用，请在 eSIM 菜单中启用它。")
	return strings.Join(lines, "\n"), nil
}

// parseTelegramActivationCode reads an SGP.22 activation code,
// "LPA:1$<SM-DP+ address>$<Matching ID>[$<SM-DP+ OID>[$<confirmation code
// required flag>]]", optionally followed by whitespace and the confirmation code.
func parseTelegramActivationCode(input string) (device.EsimDownloadParams, bool, error) {
	var params device.EsimDownloadParams
	fields := strings.Fields(input)
	if len(fields) == 0 {
		return params, false, errors.New("内容为空")
	}
	code := fields[0]
	if len(code) >= 4 && strings.EqualFold(code[:4], "LPA:") {
		code = code[4:]
	}
	parts := strings.Split(code, "$")
	if len(parts) < 3 || parts[0] != "1" {
		return params, false, errors.New("格式应为 LPA:1$SM-DP+地址$MatchingID")
	}
	smdp := parts[1]
	for _, scheme := range []string{"https://", "http://"} {
		if len(smdp) >= len(scheme) && strings.EqualFold(smdp[:len(scheme)], scheme) {
			smdp = smdp[len(scheme):]
		}
	}
	params.SMDP = strings.TrimRight(smdp, "/")
	if params.SMDP == "" {
		return params, false, errors.New("缺少 SM-DP+ 地址")
	}
	params.MatchingID = parts[2]
	params.ConfirmationCode = strings.Join(fields[1:], " ")
	required := len(parts) > 4 && parts[4] == "1"
	return params, required && params.ConfirmationCode == "", nil
}

// telegramImageFileID picks an image document, or the largest photo size.
func telegramImageFileID(message *telegramMessage) string {
	if document := message.Document; document != nil && strings.HasPrefix(document.MimeType, "image/") {
		return document.FileID
	}
	if count := len(message.Photo); count > 0 {
		return message.Photo[count-1].FileID
	}
	return ""
}

func decodeTelegramQRCode(data []byte) (string, error) {
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("不支持的图片格式：%w", err)
	}
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > telegramMaxImagePixels {
		return "", errors.New("图片尺寸过大")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", fmt.Errorf("解码图片失败：%w", err)
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		return "", err
	}
	hints := map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true}
	result, err := qrcode.NewQRCodeReader().Decode(bitmap, hints)
	if err != nil {
		return "", errors.New("图片中没有可识别的二维码")
	}
	return result.GetText(), nil
}

// downloadFile fetches a file the administrator sent, through the same
// restricted client and destination checks as Bot API calls.
func (bot *telegramBot) downloadFile(ctx context.Context, config telegramRuntimeConfig, fileID string, maxBytes int64) ([]byte, error) {
	requestContext, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var file struct {
		FilePath string `json:"file_path"`
		FileSize int64  `json:"file_size"`
	}
	if err := bot.call(requestContext, config, "getFile", map[string]any{"file_id": fileID}, &file); err != nil {
		return nil, err
	}
	tooLarge := fmt.Errorf("文件超过 %d MB", maxBytes>>20)
	if file.FileSize > maxBytes {
		return nil, tooLarge
	}
	if file.FilePath == "" || strings.HasPrefix(file.FilePath, "/") || strings.Contains(file.FilePath, "..") || strings.ContainsAny(file.FilePath, "?#%\\") {
		return nil, errors.New("Telegram returned an invalid file path")
	}
	requestContext = bot.notificationDestinationContext(requestContext)
	fileBase, err := telegramFileBaseURL(config.BaseURL)
	if err != nil {
		return nil, err
	}
	target, err := validateTelegramAPIURL(requestContext, fileBase, config.Token, file.FilePath)
	if err != nil {
		return nil, redactTelegramError(err, config.Token)
	}
	client, err := bot.httpClient(requestContext, config.Proxy)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(requestContext, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, redactTelegramError(err, config.Token)
	}
	request.Header.Set("User-Agent", "vocat-telegram-bot/1")
	response, err := client.Do(request)
	if err != nil {
		return nil, redactTelegramError(err, config.Token)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Telegram file download failed: HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, redactTelegramError(err, config.Token)
	}
	if int64(len(data)) > maxBytes {
		return nil, tooLarge
	}
	return data, nil
}

// telegramESIMLine summarizes the cached eUICC state without touching the card.
func (bot *telegramBot) telegramESIMLine(physicalID string) string {
	reader, ok := bot.server.devices.(esimCacheReader)
	if !ok {
		return ""
	}
	info, ok := reader.CachedESIMInfo(physicalID)
	if !ok {
		return ""
	}
	parts := make([]string, 0, 3)
	if eid := strings.TrimSpace(info.EID); eid != "" {
		parts = append(parts, "EID …"+tailDigits(eid, 4))
	}
	if profile := info.EnabledProfile(); profile != nil {
		parts = append(parts, "当前 "+telegramESIMProfileName(*profile))
	} else {
		parts = append(parts, "无启用 Profile")
	}
	parts = append(parts, fmt.Sprintf("共 %d 个 Profile", len(info.Profiles)))
	return "eSIM：" + strings.Join(parts, " · ")
}

func telegramESIMProfileName(profile device.EsimProfile) string {
	return firstNonEmpty(profile.Nickname, profile.Name, profile.ServiceProvider, "未命名")
}

func formatTelegramKB(bytes int64) string {
	return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
}
