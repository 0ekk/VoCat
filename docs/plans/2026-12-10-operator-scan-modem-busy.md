# Operator scans own the modem until they finish

## Design

### Rationale

On 2026-12-10 a modem (Baiwang QDC507, using the Quectel EC25 USB identity
2c7c:0125) stopped answering AT commands for about 7 minutes after an operator
scan was started from the web UI and then abandoned. Cell lock, SMS, reboot, and
snapshot refresh all failed with HTTP 504 or timeouts during that window.

Checked on the device:

- `AT+COPS=?` cannot be aborted on this firmware: sending a character after the
  command did not end it.
- While the scan runs, every AT port stops answering, not only the port that
  sent it. A scan started on `ttyUSB4` made vocat's commands on `ttyUSB3` time
  out until the scan finished.
- One scan took about 170 s, which is longer than the previous 150 s scan
  timeout plus the session's 15 s recovery allowance.

Before this change, cancelling the HTTP request released vocat's wait and the
device op lock, but the modem kept scanning. Every queued operation then hit
its own short timeout, and the AT session was marked stale, reopened, and failed
its `ATI` probe. The result was a cascade of misleading errors.

### Decisions

- `ScanOperators` runs `AT+COPS=?` with `context.WithoutCancel` and the scan
  timeout. A scan always runs to completion and keeps `opMu` until the modem
  answers.
- `managedDevice.scanning` (guarded by `Manager.mu`) is set while the scan holds
  `opMu`. `Manager.lookup`, the first step of almost every device operation,
  returns `ErrOperatorScanInProgress` while it is set. This only turns "wait for
  `opMu` until the caller's timeout" into "fail immediately"; no operation runs
  concurrently with a scan that could not before. `Get` and `List` (cached
  state) do not use `lookup` and are unaffected. A second scan request also
  fails fast instead of stacking another multi-minute scan.
- The scan timeout and the session's recovery allowance for `AT+COPS=?` share
  `modem.OperatorScanTimeout` = 240 s (Quectel documents up to 180 s; 170 s was
  observed). The manager's `ScanTimeout` default also bounds the existing
  re-register and registration-lock waits, which may now wait up to 240 s instead
  of 150 s.
- The scan is not moved to a second AT port: the scan blocks every port on the
  affected firmware, so it would not help.

### Impact

- API: device operations return HTTP 409 with error code
  `operator_scan_in_progress` while a scan runs, instead of 504 `modem_timeout`.
  The operator scan stream reports the same condition as a `failed` event when
  a scan is already running.
- The background snapshot refresh logs "modem snapshot refresh deferred" at
  debug level during a scan, instead of a warning every 5 seconds.
- Web UI: the operator selection dialog warns that a scan takes 1-4 minutes,
  cannot be stopped, and blocks other modem operations even after the dialog is
  closed.
- No frontend integration guide exists for the device API yet, so this error code
  is recorded here.

## Implementation record

### 2026-12-10

- Implemented the decisions above in `internal/device/scan.go`,
  `internal/device/manager.go`, `internal/device/types.go`,
  `internal/modem/types.go`, `internal/modem/session.go`,
  `internal/server/device_api.go`, `cmd/vocat/main.go`, and the operator
  selection dialog.
- Regression check: `TestOperatorScanOwnsModemAfterCallerLeaves`
  (internal/device). It fails on the previous code with
  `ExecuteAT during scan = <nil>`, the production failure mode.
- Updated `TestSessionBoundsStaleResponseRecovery` for the 240 s allowance and
  added `operator_scan_in_progress` to
  `TestRecoveryErrorsDescribeBusyAndUnavailableDevices`.
