import assert from "node:assert/strict";
import test from "node:test";
// @ts-expect-error Browser harness module has no TypeScript declaration.
import { inParallel } from "./browser/in-parallel.mjs";

// Work that ends only when told to, so the order of ending is the test's choice.
function steps() {
  const started: string[] = [], ends = new Map<string, { ok: () => void; fail: (error: Error) => void }>();
  const work = (item: string) => new Promise<string>((ok, fail) => { started.push(item); ends.set(item, { ok: () => ok(`${item}!`), fail }); });
  const turn = () => new Promise((resolve) => setImmediate(resolve));
  return { started, work, end: async (item: string) => { ends.get(item)!.ok(); await turn(); }, fail: async (item: string, error: Error) => { ends.get(item)!.fail(error); await turn(); } };
}

test("results keep the order of the items, and no more than the limit run at once", async () => {
  const s = steps();
  const all = inParallel(["a", "b", "c"], 2, s.work);
  assert.deepEqual(s.started, ["a", "b"]);
  await s.end("b");
  assert.deepEqual(s.started, ["a", "b", "c"]);
  await s.end("c"); await s.end("a");
  assert.deepEqual(await all, ["a!", "b!", "c!"]);
});

test("a limit of one runs the items one after the other", async () => {
  const s = steps();
  const all = inParallel(["a", "b"], 1, s.work);
  assert.deepEqual(s.started, ["a"]);
  await s.end("a");
  assert.deepEqual(s.started, ["a", "b"]);
  await s.end("b");
  assert.deepEqual(await all, ["a!", "b!"]);
});

test("the first failure is thrown at once, and nothing new starts after it", async () => {
  const s = steps();
  let thrown: unknown;
  const all = inParallel(["a", "b", "c"], 2, s.work).catch((error: unknown) => { thrown = error; });
  await s.fail("a", new Error("login failed"));
  assert.equal((thrown as Error | undefined)?.message, "login failed");
  await s.end("b"); await all;
  assert.deepEqual(s.started, ["a", "b"]);
});
