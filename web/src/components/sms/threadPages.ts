import type { SMSMessage } from "../../types";

export function toTs(value?: string | number | null): number {
  const t = new Date(value as string).getTime();
  return Number.isFinite(t) ? t : 0;
}

// Orders messages by (timestamp, id): the order the server pages a thread by,
// since a message synced late from modem storage has a higher id than newer ones.
export function compareMessages(a: SMSMessage, b: SMSMessage): number {
  return toTs(a.timestamp) - toTs(b.timestamp) || a.id - b.id;
}

export function sortMessages(list: SMSMessage[]): SMSMessage[] {
  return [...list].sort(compareMessages);
}

// Joins a reloaded newest page of the thread on screen with the older
// messages the user already loaded by scrolling up, so a refresh keeps them.
// Both lists are sorted oldest first. Returns null when the page must be
// shown alone: a short page is the whole thread, and a page that does not
// overlap what is shown may leave a gap between the two ranges.
export function mergeNewestPage(shown: SMSMessage[], page: SMSMessage[], pageSize: number): SMSMessage[] | null {
  if (page.length === 0 || page.length < pageSize) return null;
  const older = shown.filter((message) => compareMessages(message, page[0]) < 0);
  if (older.length === 0 || older.length === shown.length) return null;
  return [...older, ...page];
}
