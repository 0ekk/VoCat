# Telegram bot: eSIM profile management, full device status and SMS history

Date: 2026-12-18

## Plan

### Rationale

The Telegram bot could list installed eSIM profiles and switch between them,
but profile download, disable and delete were only available in the web UI or
the HTTP API, and `/status` left out state the web overview shows (device
errors, cellular data, eSIM, SMS storage, APN). Administrators who manage a
modem remotely from Telegram had to open the web UI for these.

### Decisions

- **One eSIM menu, state-specific buttons.** `/esim <device>` (and the device
  menu's eSIM button) lists every eUICC with its EID tail and free NVRAM. An
  enabled profile gets *Disable*; a disabled profile gets *Enable* and *Delete*;
  each eUICC gets *Download*. Buttons carry callback data
  `es:<token>:enable|disable|delete|download`; the token is a one-shot
  `menu_esim_profile` pending action holding device, ICCID and eUICC AID.
- **Every change is confirmed.** Enable, disable, delete and download each
  create a one-time confirmation (`esim_switch`, `esim_disable`,
  `esim_delete`, `esim_download`) with the existing 2-minute TTL. Before the
  confirmation is offered, the eUICC is re-read and the request is refused when
  the profile is in the wrong state (deleting an enabled profile, disabling a
  disabled one, enabling an enabled one).
- **Enable uses the coordinated switch.** `executeESIMSwitch` now calls
  `Server.SwitchESIMProfile`, the transition the web UI and MCP use (VoWiFi
  maintenance, RF-off, SMS-sync serialization, target card policy). The earlier
  bot path called `devices.ESIMSwitchProfile` directly and re-requested
  cellular data itself; it now behaves like the web UI, which leaves cellular
  data off after a switch.
- **Disable and delete call the device layer like the HTTP API.**
  `devices.ESIMDisableProfile` and `devices.ESIMDeleteProfile`, exactly as
  `handleEsimDisable` and `handleEsimDelete` do.
- **Download input: text or QR image.** The administrator sends an SGP.22
  activation code (`LPA:1$<SM-DP+>$<Matching ID>[$<OID>[$<flag>]]`), optionally
  followed by the confirmation code, or a photo / image document of the QR
  code whose caption is the confirmation code. When the code's
  confirmation-code-required flag is `1` and no code was given, the bot asks
  for it. The IMEI sent to the SM-DP+ is the live snapshot IMEI, falling back
  to the configured modem IMEI, the same value the web UI sends.
- **QR decoding dependency.** `github.com/makiuchi-d/gozxing` v0.1.1 (pure
  Go port of ZXing; MIT for the port, Apache-2.0 for the original ZXing code;
  pulls in `golang.org/x/xerrors`). The user approved adding a QR
  decoder. Images are fetched with `getFile` and the Bot API file endpoint
  (`/file/bot<token>/<path>`, derived by `telegramFileBaseURL` for base URLs
  and `/bot%s/%s` templates) through the same restricted HTTP client and
  public-address check as other Bot API calls. Limits: 10 MiB per file and
  16 Mi pixels per image, checked before the image is decoded.
- **Status reads cached state only.** `/status` and the device status button
  now add: lifecycle (normal / degraded / unresponsive) and the device error,
  signal percent and channel, cellular data phase, interface and public IP
  (only while developer mode is active, like the web overview), the cached eSIM
  state (EID tail, enabled profile, profile count) from the new
  `Manager.CachedESIMInfo`, SMS storage usage, APN, snapshot warnings, VoWiFi
  policy and the snapshot time. Nothing in the report sends an AT command or an
  APDU. A report longer than one Telegram message is split between device
  blocks.
- **Language.** New bot strings are Chinese like the rest of the bot, at the
  user's explicit request. Code, comments and error values stay English.
- **No new slash commands.** The features are reachable from `/menu` and
  `/esim`; `/switch` keeps working and goes through the same confirmation.

### Impact

- `internal/server/telegram_esim.go` (new): eSIM menu, confirmations,
  executors, activation-code parser, QR decoder, file download. The existing
  `sendESIMProfiles`, `confirmESIMSwitch` (now `confirmESIMProfileAction`)
  and `executeESIMSwitch` moved here from `telegram_bot.go`.
- `internal/server/telegram_bot.go`: message photo/document/caption fields,
  download parameters on pending actions and input state, callback routing,
  input handling, help text, status report, `promptInput` and
  `telegramCancelInputKeyboard` helpers.
- `internal/server/telegram_url.go`: `telegramFileBaseURL`.
- `internal/device/esim.go`: exported `Manager.CachedESIMInfo`.
- New audit actions: `telegram.esim.disable`, `telegram.esim.delete`,
  `telegram.esim.download`.
- `go.mod` / `go.sum`, `NOTICE`, `LICENSES/gozxing-MIT-ZXing-Apache-2.0.txt`
  (`.gitignore` ignores `*.txt`; add it with `git add -f` like the other
  license files), README files.
- The MCP plan (`docs/API_MCP_DEVELOPMENT_PLAN.md`) still excludes eSIM
  download/delete/rename for MCP tools; that decision is unchanged.

### Tech debt

- **Disable does not quiesce runtimes.** What was cut: disabling the active
  profile does not stop VoWiFi or put the cellular data runtime into
  maintenance first, the same as the HTTP `actions/disable` endpoint. Why: it
  keeps the bot on the API's existing behavior and avoids designing a new
  "no active profile" lifecycle state in this change. Known limit: after a
  disable, VoWiFi and cellular data fail until another profile is enabled; on
  native-QMI devices with an active VoWiFi session the disable may wait for
  the QMI lease until its 2-minute timeout. Replacement: a
  `Server.DisableESIMProfile` that mirrors `switchESIMProfile` (lock
  `smsSyncMu`, VoWiFi maintenance and quiesce, data runtime maintenance,
  device config update) used by both the HTTP handler and the bot. Marked with
  `TODO(tech-debt)` in `executeESIMDisable`.
- **No download progress.** The bot sends one "downloading" message and the
  final result; it does not stream the device layer's progress steps. Add by
  editing one progress message from the `ESIMDownloadProfile` callback if
  downloads turn out slow enough to need it.

### Follow-up: SMS history and profile rename

Rationale: administrators also need to read the SMS a modem has received or
sent, and to rename a profile, without opening the web UI.

Decisions:

- **SMS history list.** `/sms_list <device>` and a new device-menu button
  (callback operation `sms_list`) show the device's stored SMS, five per page,
  newest first. The history is the same hardware-keyed view as the web UI
  (`Server.smsStoreFilter`, which resolves the configured ID to the modem
  IMEI), so it also works while the modem is offline. Each entry shows the
  direction, peer, unread mark (inbound) or delivery state (outbound), time,
  local number or ICCID tail, and the decoded body cut to 300 runes, which keeps
  a page under Telegram's 4096 UTF-16 unit limit even for emoji-only bodies.
  Viewing does not mark messages read. This adds one slash command, so the
  earlier "No new slash commands" decision no longer holds for SMS.
- **Keyset paging by time and ID.** `ListSMSMessages` orders by
  `message_time DESC, id DESC`, but a modem sync can store an old message
  after newer ones, so an ID-only cursor (the existing `BeforeID`) skips such
  messages. `store.SMSFilter` gains `OlderThan store.SMSPosition{Time, ID}`,
  which keeps rows with `message_time < t OR (message_time = t AND id < id)`.
  The bot's "older" button is a `menu_sms_page` pending action (15-minute menu
  TTL, not consumed, callback prefix `sl`) that holds the last message's
  position. No schema change.
- **Profile rename.** Every profile in the eSIM menu gets a *Rename* button
  (`es:<token>:rename`). The bot asks for the new name, collapses whitespace
  (so a multi-line message becomes one line), rejects names over 64
  characters (the SGP.22 limit, checked again by the device layer) and keeps
  the input open for another try. It then calls `devices.ESIMRenameProfile`
  like the HTTP rename endpoint. Rename runs without a confirmation step
  because a nickname is reversible and only labels the profile; it is audited
  as `telegram.esim.rename`.

Impact: `internal/server/telegram_sms.go` (new), `telegram_bot.go` (command,
callback, device menu, input routing, help, `SMSBefore` on pending actions,
target ICCID/AID on input state), `telegram_esim.go` (rename button, input
handler, executor), `internal/store/models.go` and `sms.go`
(`SMSPosition`, `OlderThan`), README files. The web thread endpoint's
`before_id` cursor had the same ID-only limitation; it is fixed in
`docs/plans/2026-12-18-sms-thread-keyset-paging.md`.

## Implementation record

### 2026-12-18

Implemented as planned above.

Verification:

- `go test ./internal/server/ -run 'Telegram|JoinTelegram'`: all Telegram
  tests pass, including the new ones in
  `internal/server/telegram_esim_test.go`:
  activation-code parsing, QR decoding round trip (generated with gozxing's
  encoder) plus the no-QR and oversized-image errors, file URL derivation for
  base and template URLs, per-state menu buttons, refusal to delete an enabled
  profile, confirm-then-execute for delete and disable with the right ICCID and
  AID, the QR photo → confirmation code → download flow (including the file
  URL and the IMEI passed to the device layer), enable going through the
  coordinated switch, the status block content, and chunking.
- `go test ./internal/server/ ./internal/device/`: pass.
  `go test -race ./internal/server/ -run 'Telegram|JoinTelegram|ESIM|Esim'`:
  pass. `go vet ./internal/...`: clean.
- `go test ./...` failures, all present on the unchanged `HEAD` as well:
  `cmd/vocat`, `web` and `web/e2e/fixture` fail setup because `web/dist` is
  not built in this checkout; six `internal/vowifi/ims` tests time out on
  loopback UDP on this host (same six fail on a clean `HEAD` worktree).
- Not verified on hardware: no real eUICC download, disable or delete was run,
  and no real Telegram photo was decoded.

### 2026-12-18: SMS history and profile rename

Implemented as described in "Follow-up: SMS history and profile rename".

Verification:

- `TestListSMSMessagesOlderThanFollowsTimeOrder` (store) pages one message
  at a time through four messages whose ID order differs from time order and
  gets every message once, newest first.
  `TestTelegramSMSListPagesNewestFirst` opens the list from the device menu
  and follows the "older" button to the last page. Both tests fail when the
  cursor is switched to ID-only (checked by temporarily changing the clause).
- `TestTelegramESIMRenameFromMenu`: rename button, over-long name refused with
  the input kept, whitespace collapsed, device call with the right ICCID and
  AID. The menu test now expects `disable,rename,enable,rename,delete,download`.
- `go vet ./internal/...`: clean. `go test ./internal/...`: everything
  passes except the same six `internal/vowifi/ims` loopback UDP timeouts
  listed above. `go test -race ./internal/server/ -run
  'Telegram|JoinTelegram|ESIM|Esim|SMS'`: pass.
- Not verified against a live bot or modem: no real Telegram paging or eUICC
  rename was run.
