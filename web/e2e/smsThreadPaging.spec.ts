import { expect, test } from "@playwright/test";

test.use({ baseURL: "https://127.0.0.1:17475" });

const base = Date.UTC(2026, 0, 1);
const message = (id: number) => ({
  id,
  message_id: `m${id}`,
  device_id: "EC20",
  modem_imei: "860000000000002",
  iccid: "8944000000000000001",
  imsi: "001010000000001",
  peer: "10086",
  direction: "inbound",
  body: `message ${id}`,
  content: `message ${id}`,
  decode_status: "decoded",
  sender: "10086",
  type: "sms",
  timestamp: new Date(base + id * 60_000).toISOString().replace(".000Z", "Z"),
  status: "received",
  source: "cellular_at",
});
const range = (from: number, to: number) => Array.from({ length: to - from + 1 }, (_, index) => message(from + index));

test("older SMS loaded by scrolling up survive the periodic thread refresh", async ({ page, request }) => {
  const reset = await request.post("/__e2e/reset", { headers: { "X-VoCat-E2E": "fixture" } });
  expect(reset.status()).toBe(204);
  await page.addInitScript(() => localStorage.setItem("vocat_disclaimer_agreed_at", String(Date.now())));

  let olderServed = false;
  await page.route("**/api/sms/contacts*", (route) =>
    route.fulfill({
      json: {
        data: [{
          device_id: "EC20", modem_imei: "860000000000002", iccid: "8944000000000000001", imsi: "001010000000001",
          peer: "10086", last_content: "latest", last_timestamp: message(100).timestamp,
          direction: "inbound", last_sms_id: 100, unread_count: 0, message_count: 100,
        }],
      },
    }),
  );
  await page.route("**/api/sms/thread*", (route) => {
    const query = new URL(route.request().url()).searchParams;
    if (query.get("before_id")) {
      expect(query.get("before_id")).toBe("21");
      expect(query.get("before_ts")).toBe(message(21).timestamp);
      olderServed = true;
      return route.fulfill({ json: { data: range(1, 20) } });
    }
    // Once the older page is on screen, a new message arrives, so the next
    // refresh returns a newest page that has moved by one.
    return route.fulfill({ json: { data: olderServed ? range(22, 101) : range(21, 100) } });
  });

  await page.goto("/login?redirect=%2Fsms");
  await page.locator('input[autocomplete="username"]').fill("admin");
  await page.locator('input[autocomplete="current-password"]').fill("browser-test-local-password");
  await page.getByRole("button", { name: "Sign In", exact: true }).click();

  await page.getByRole("button", { name: /10086/ }).first().click();
  const thread = page.locator(".sms-detail-scroll");
  await expect(thread.getByText("message 100", { exact: true })).toBeVisible();

  await thread.evaluate((element) => {
    element.scrollTop = 0;
    element.dispatchEvent(new Event("scroll"));
  });
  await expect(thread.getByText("message 1", { exact: true })).toBeAttached();

  // The 5 s poll renders the moved newest page; the older page must remain.
  await expect(thread.getByText("message 101", { exact: true })).toBeAttached({ timeout: 15_000 });
  await expect(thread.getByText("message 1", { exact: true })).toBeAttached();
  await expect(thread.getByText("message 21", { exact: true })).toBeAttached();
});
