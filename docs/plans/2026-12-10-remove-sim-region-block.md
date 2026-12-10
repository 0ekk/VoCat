# Remove the SIM home-region block (MCC 460/461)

## Design

### Rationale

The product denied data, SMS, and VoWiFi to SIM cards whose IMSI home MCC was
460 or 461 (mainland China). The block was removed under separate written
authorization from the copyright holder (LICENSE section 18). The LICENSE text
itself is unchanged.

### Decisions

- Delete the feature instead of emptying the MCC table, so no dead guard code
  remains:
  - `device.BlockedMCCs`, `device.RegionBlockReason`,
    `Manager.regionBlockError`, and `device.ErrRegionBlocked`.
  - Guards in `SetNetwork` (QMI and AT paths), `SendSMS`, the VoWiFi enable
    handler, and the Telegram bot VoWiFi command.
  - The periodic `enforceCardRegion` / `liftCardRegionBlock` loop in
    `cmd/vocat`, which forced airplane mode and wrote `auto_region_block`
    card policies.
  - The MCC 460/461 exclusion in `enforceDefaultSafeCardPolicy`: such cards
    now get the same default RF-safe VoWiFi policy as any other new card.
- Keep the IMSI helpers (`CardMCCMNC`, `CardMCCMNCWithLength`,
  `IsPlaceholderIMSI`); they moved from `internal/device/region.go` to
  `internal/device/imsi.go`.
- Keep the separate +86 SMS recipient block in `internal/device/sms_policy.go`;
  it is out of scope for this change.
- No data migration for existing `auto_region_block` card policies. Those rows
  stay at network off, VoWiFi off, airplane on. Nothing enforces them anymore,
  and the user clears them by toggling VoWiFi or roaming data, which rewrites
  the card policy.

### Impact

- API: the device modem summary no longer returns `service_blocked` or
  `blocked_reason`. The `region_blocked` error code (HTTP 403) and the
  `region_blocked` SMS submission status are no longer produced. The web UI
  never read the two summary fields; they were removed from `web/src/types.ts`.
- UI: the disclaimer no longer claims MCC 460/461 cards are forced into airplane
  mode.
- Test helpers renamed to drop the "region" prefix: `testLogger`,
  `newIMSITestServer` (server); `testLogger`, `newTestStore`,
  `newTestManager`, `testDeviceID` (cmd/vocat). The server fakes moved to
  `internal/server/device_fakes_test.go`.

## Implementation record

### 2026-12-10

- Removed the region block as described above.
- Regression checks that fail if a 460 block comes back:
  - `TestSetNetworkAllowedForMCC460SIM` (internal/device)
  - `TestHandleVoWiFiEnabledAllowsMCC460SIM` (internal/server)
  - `TestDefaultSafeCardPolicyAppliesToMCC460SIM` (cmd/vocat)
- Verified with `go build ./...`, `go vet ./...`, and `go test ./...`. The
  only failures are in `internal/vowifi/ims` (UDP loopback timeouts). They fail
  the same way on the unchanged baseline, so they are not caused by this change.
- Not verified: the web build (`npm run build`), because `web/node_modules`
  is not installed. The web changes only remove two unused optional type fields
  and edit disclaimer text.
