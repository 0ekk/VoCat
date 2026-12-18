# SMS thread paging by timestamp and ID

Date: 2026-12-18

## Plan

### Rationale

`GET /api/sms/thread` returns messages ordered by `message_time DESC, id DESC`
but paged with `id < before_id`. A message synced late from modem storage has
a higher ID than newer messages, so when the web inbox loads an older page with
the oldest shown message's ID, such a message is never returned. The inbox
already sends the oldest shown message's `timestamp` as `before_ts`, but the
server ignored it.

### Decisions

- **Server-only fix.** When `before_id` and an RFC 3339 `before_ts` are both
  present, the handler uses the keyset filter `store.SMSFilter.OlderThan`
  (`message_time < t OR (message_time = t AND id < before_id)`), added for the
  Telegram SMS list (`docs/plans/2026-12-18-telegram-esim-management.md`).
  The web inbox needs no change.
- **Backward compatible.** `before_id` alone, or with a `before_ts` that does
  not parse, keeps the old `id < before_id` filter. No new parameter, no
  versioned path, no schema change.
- **Frontend guide.** `docs/integration/frontend-sms-thread.md` describes the
  thread endpoint, the cursor and the inbox page flow.

### Impact

- `internal/server/sms_api.go`: `handleSMSThread` reads `before_ts`.
- `internal/server/sms_api_test.go`: `TestSMSThreadPagesByTimestampAndID`.
- `docs/integration/frontend-sms-thread.md` (new).
- The inbox's refresh dropping older pages is handled in the follow-up below.

### Follow-up: keep older pages across the inbox refresh

Rationale: every 5 seconds the inbox reloads the newest 80 messages of the
open thread and replaced the whole list with them, so older pages loaded by
scrolling up disappeared within 5 seconds.

Decisions:

- **Merge, not replace.** `mergeNewestPage` (new
  `web/src/components/sms/threadPages.ts`) keeps the shown messages older than
  the reloaded page's oldest message and appends the page. It applies only
  when the same device filter and thread are on screen
  (`shownThreadRef` in `SmsPage.tsx`), the page is full, and the page
  overlaps the shown list; otherwise the page replaces the list as before.
  `hasMore` keeps its value after a merge.
- **One ordering function.** `toTs` and `sortMessages` move from
  `smsText.ts` to `threadPages.ts` next to `compareMessages`, so sorting and
  merging use the same `(timestamp, id)` order. `threadPages.ts` has no
  runtime imports, so the node test can load it.
- **Deletes and late pages.** A deleted message is removed from the shown
  list before the refresh. `loadMore` drops a page whose thread, device or
  cursor message is no longer on screen; before this change such a page could
  be prepended to another thread, and the next refresh used to hide that.
- Known limit: a message older than the newest page that another client or
  the OTP cleanup deletes stays visible until another thread is opened, the
  device filter changes or the page reloads. Stated in the guide.

## Implementation record

### 2026-12-18

Implemented as planned.

Verification:

- `TestSMSThreadPagesByTimestampAndID` pages one message at a time through a
  thread whose oldest message has the highest ID, sending the oldest returned
  message's `timestamp` and `id` exactly as the inbox does, and gets
  `three,two,one`. With `before_ts` ignored (temporary change) it gets only
  `three,two`, so the test detects the bug.
- The guide's statements were checked against `handleSMSThread`,
  `smsStoreFilter`, `storedSMSResponse`, `queryLimit`, `deleteSMSMessages`,
  `web/src/api.ts`, `web/src/components/sms/smsApi.ts`,
  `web/src/components/sms/smsText.ts` and `web/src/pages/SmsPage.tsx`.
- The backend fix needs no frontend change.

### 2026-12-18: keep older pages across the inbox refresh

Implemented as described in the follow-up above.

Verification:

- `web/test/smsThreadPages.test.mjs` (node test): `(timestamp, id)` sorting,
  keeping older pages, the page replacing its own range, and the three
  "show alone" cases. Making `mergeNewestPage` always return `null` fails
  two of them.
- `web/e2e/smsThreadPaging.spec.ts` (Playwright, Chromium headless shell
  against the e2e fixture with stubbed `/api/sms/contacts` and
  `/api/sms/thread`): opens a 100-message thread, scrolls up, checks the
  request carries `before_id=21` and the matching `before_ts`, waits for the
  5-second refresh to render a newly arrived message 101, then checks messages
  1 and 21 are still there. With the merge disabled it fails on message 1; with
  the fix it passed 3 of 3 runs.
- `npm test`: 61 pass (55 before). `npm run build` (tsc and Vite): pass.
  `npx playwright test`: 36 pass. `go vet ./...` and
  `go test ./cmd/... ./web/...` pass with `web/dist` built.
- Local setup note: npm 12 refuses the three lockfile entries resolved to
  `registry.npmmirror.com` (`allow-remote=none`). The dependencies were
  installed with those URLs pointed at `registry.npmjs.org` for the install
  only (same integrity hashes). The lockfile itself is fixed in
  `docs/plans/2026-12-18-npm-lockfile-registry.md`.
