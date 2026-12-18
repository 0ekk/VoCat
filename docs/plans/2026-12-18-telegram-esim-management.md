# Telegram bot: eSIM profile management and full device status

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
