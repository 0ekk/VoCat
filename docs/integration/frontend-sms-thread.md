# SMS thread：Frontend integration documentation

This guide covers reading and deleting one SMS conversation (thread) through
`/api/sms/thread`, and how the web inbox (`web/src/pages/SmsPage.tsx`) pages
through it. The thread list itself comes from `GET /api/sms/contacts` and is
not covered here.

## Model

- **Stored:** every SMS the server has received, sent or synced from modem
  storage is one row in `sms_messages`: modem IMEI, configured device ID,
  ICCID, IMSI, local number, peer, direction (`inbound`, `received` or
  `outbound`), body, message time (whole seconds), status, source, delivery
  state and a read flag.
- **Derived:** a thread is not stored. It is every message that matches one
  peer plus the hardware and subscription filters below. Message history is
  keyed to the modem's IMEI, so it stays attached to the same hardware after
  the configured device ID is renamed.
- **Order:** a thread is ordered by `(timestamp, id)`. Message ID order is not
  time order: a message synced late from modem storage gets a higher ID than
  newer messages. Paging therefore needs both values.
- **What the user sees:** the inbox shows messages oldest at the top, newest at
  the bottom, loads older pages when the user scrolls up, and keeps those
  older pages while it refreshes the newest page every 5 seconds.

## `GET /api/sms/thread`

Query parameters:

| Parameter | Meaning |
| --- | --- |
| `peer` | Required. The counterpart number or sender name, matched exactly after trimming. Missing → `400 invalid_peer`. |
| `device_id` | Configured device ID. Empty or `all` means every device. A configured ID is resolved to the modem IMEI (the live modem's IMEI when it is present, otherwise the configured IMEI); a device without any IMEI, or an unknown ID, filters by `device_id` instead. |
| `modem_imei` | Used only when `device_id` is empty or `all`. |
| `iccid`, `imsi` | Exact subscription filters. The inbox sends `iccid` when the thread has one, otherwise `imsi`. |
| `limit` | Page size. Default 100; a missing, non-numeric or non-positive value means 100; values above 1000 are capped at 1000. |
| `before_id`, `before_ts` | Cursor for older messages: send the `id` and `timestamp` of the oldest message already shown, `timestamp` unchanged. With both, the page holds messages strictly older than that message in `(timestamp, id)` order. With `before_id` alone, or a `before_ts` that is not RFC 3339, the server falls back to `id < before_id`, which can skip messages synced late; `before_ts` without `before_id` is ignored. |

Response: `200` with `{"data": [...]}`. Within a page the messages are ordered
oldest first; the page itself is the newest `limit` messages before the
cursor. Each message has:

`id`, `message_id`, `device_id`, `modem_imei`, `iccid`, `imsi`,
`local_phone`, `peer`, `direction`, `body` and `content` (the same decoded
display text), `decode_status` (`decoded`, `failed` or `empty`),
`decode_error`, `sender` (the peer for received messages, empty for sent),
`recipient` (the peer for sent messages, empty for received), `type`
(always `sms`), `timestamp` (RFC 3339 in UTC, whole seconds, for example
`2023-11-14T22:13:20Z`), `status`, `source`, `parts_total`,
`delivery_state`.

Side effect: unread received messages (`inbound` or `received`) in the
returned page are marked read in the database. A failure to mark them is
logged and does not fail the request. The response does not carry the read
flag.

Errors: `400 invalid_peer`; `500 database_error` when the query fails.

Compatibility: `before_ts` was already sent by the web inbox but ignored by
the server until this change. A client that sends only `before_id` keeps the
old behavior. There is no versioned path; the endpoint stays `/api/sms/thread`.

## `DELETE /api/sms/thread`

Takes the same `peer`, `device_id`, `modem_imei`, `iccid` and `imsi`
parameters; `limit` and the cursor are ignored. The server selects the newest
1000 matching messages and deletes them:

1. Under the SMS sync lock, each message that was synced from modem storage
   (`source` `cellular_at` with a modem message ID) is deleted from the modem
   first. A modem error stops the request with the device error code, and no
   database row is deleted.
2. The selected rows are deleted from the database.

Response: `200` with `{"data": {"deleted": <count>}}`. `404 not_found` when
no message matches. A thread with more than 1000 messages needs another
`DELETE`. Other methods return `405 method_not_allowed` with
`Allow: GET, DELETE`.

## Page flow in the web inbox

`SmsPage.tsx` uses a page size of 80 (`THREAD_PAGE`). The `api()` helper
returns the `data` field with camelCase keys, so `timestamp` reaches the page
as the same string the server sent.

```mermaid
sequenceDiagram
    participant User
    participant Inbox as SmsPage
    participant API as /api/sms/thread
    User->>Inbox: open a thread
    Inbox->>API: GET peer, device or modem_imei, iccid or imsi, limit=80
    alt request fails
        API-->>Inbox: error
        Inbox-->>User: error state for the list
    else page returned
        API-->>Inbox: newest 80 messages, oldest first
        Inbox-->>User: show page, scroll to bottom, clear unread badge
        Note over Inbox: hasMore = page length is 80
    end
    User->>Inbox: scroll within 80 px of the top
    alt hasMore and no load in progress
        Inbox->>API: GET ... limit=80, before_ts and before_id of the oldest shown message
        API-->>Inbox: next older page, oldest first
        Inbox-->>User: prepend page, keep scroll position
        Note over Inbox: hasMore = page length is 80; errors are ignored
    else nothing more
        Inbox-->>User: no request
    end
    loop every 5 s while the tab is visible
        Inbox->>API: GET newest page of the open thread (no cursor)
        API-->>Inbox: newest 80 messages
        alt same device and thread on screen, full page that overlaps it
            Inbox-->>User: keep shown messages older than the page, replace the rest with the page
        else otherwise
            Inbox-->>User: show the page alone, hasMore = page length is 80
        end
    end
```

The client sorts every page by `(timestamp, id)` ascending, the same order the
cursor follows, so the oldest shown message is the first element
(`web/src/components/sms/threadPages.ts`).

Reloading the thread on screen (the 5-second poll, the refresh after sending
or deleting a message, the refresh button, or opening the same thread again)
goes through `mergeNewestPage`. When the device filter and thread key are
unchanged, the page is full (80 messages) and it overlaps the shown list, the
inbox keeps the shown messages older than the page's oldest message, puts the
page after them, and leaves `hasMore` as it was. A shorter page is the whole
thread and replaces the list; a page that does not overlap the shown list
replaces it too, because messages could be missing between the two ranges.
Within the page's range the server's data wins, so new, changed or deleted
messages there show up at once.

Other rules that keep the merged list correct:

- Deleting one message removes it from the shown list before the refresh,
  because the refresh only reloads the newest page.
- An older page is discarded when, by the time it arrives, another thread or
  device is open or a reload has replaced the list (its first message is no
  longer the cursor message). Scrolling up again loads it.
- A message older than the newest page that is removed on the server by
  another client or by the automatic OTP cleanup stays on screen until the
  user opens another thread, changes the device filter or reloads the page.
