import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import ts from "typescript";

const source = await readFile(new URL("../src/components/sms/threadPages.ts", import.meta.url), "utf8");
const compiled = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.ES2022, target: ts.ScriptTarget.ES2022 },
});
const { mergeNewestPage, sortMessages } = await import(
  `data:text/javascript;base64,${Buffer.from(compiled.outputText).toString("base64")}`
);

const at = (seconds) => new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString().replace(".000Z", "Z");
const message = (id, seconds) => ({ id, timestamp: at(seconds), body: `m${id}` });
const ids = (list) => list.map((m) => m.id);

test("sorts by timestamp, then id, like the server pages", () => {
  // id 9 was synced late from modem storage but is the oldest message.
  assert.deepEqual(ids(sortMessages([message(3, 20), message(9, 10), message(2, 20)])), [9, 2, 3]);
});

test("a refreshed newest page keeps older pages loaded by scrolling up", () => {
  const shown = [message(1, 1), message(2, 2), message(3, 3), message(4, 4), message(5, 5)];
  // A new message arrived: the newest page of 3 is now 4, 5, 6.
  const page = [message(4, 4), message(5, 5), message(6, 6)];
  assert.deepEqual(ids(mergeNewestPage(shown, page, 3)), [1, 2, 3, 4, 5, 6]);
});

test("the refreshed page replaces its own range, so deletions and edits there apply", () => {
  const shown = [message(1, 1), message(2, 2), message(3, 3), message(4, 4)];
  const page = [message(2, 2), message(4, 4), message(5, 5)];
  assert.deepEqual(ids(mergeNewestPage(shown, page, 3)), [1, 2, 4, 5]);
});

test("a short page is the whole thread and is shown alone", () => {
  const shown = [message(1, 1), message(2, 2), message(3, 3)];
  assert.equal(mergeNewestPage(shown, [message(2, 2), message(3, 3)], 3), null);
  assert.equal(mergeNewestPage(shown, [], 3), null);
});

test("a page that does not overlap what is shown is shown alone", () => {
  const shown = [message(1, 1), message(2, 2)];
  assert.equal(mergeNewestPage(shown, [message(7, 7), message(8, 8), message(9, 9)], 3), null);
});

test("nothing older on screen means the page is shown alone", () => {
  const page = [message(4, 4), message(5, 5), message(6, 6)];
  assert.equal(mergeNewestPage([message(5, 5), message(6, 6)], page, 3), null);
  assert.equal(mergeNewestPage([], page, 3), null);
});
