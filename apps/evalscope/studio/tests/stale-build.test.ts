import { describe, expect, it } from "vitest";
import { loadPage, type ReloadDeps } from "../src/utils/staleBuild";

function deps(now: number, stored: Record<string, string> = {}) {
  const reloads: number[] = [];
  const d: ReloadDeps = {
    now: () => now,
    storage: { getItem: (k) => stored[k] ?? null, setItem: (k, v) => void (stored[k] = v) },
    reload: () => reloads.push(now),
  };
  return { d, reloads, stored };
}

const missingChunk = () =>
  Promise.reject(new TypeError("Failed to fetch dynamically imported module: /studio/assets/TaskResultsRoute-old.js"));

describe("loadPage", () => {
  it("returns the module when it loads", async () => {
    const { d, reloads } = deps(1000);
    await expect(loadPage(() => Promise.resolve({ default: 1 }), d)).resolves.toEqual({ default: 1 });
    expect(reloads).toEqual([]);
  });

  it("reloads once when a page chunk of an old build is gone, and never settles", async () => {
    const { d, reloads, stored } = deps(100_000);
    let settled = false;
    void loadPage(missingChunk, d).then(
      () => (settled = true),
      () => (settled = true),
    );
    await new Promise((r) => setTimeout(r, 10));
    expect(reloads).toEqual([100_000]);
    expect(Object.values(stored)).toEqual(["100000"]);
    expect(settled).toBe(false);
  });

  it("rethrows a second failure within a minute instead of reloading in a loop", async () => {
    const { d, reloads } = deps(130_000, { "evalscope-studio.stale-build-reload": "100000" });
    await expect(loadPage(missingChunk, d)).rejects.toThrow(/dynamically imported module/);
    expect(reloads).toEqual([]);
  });

  it("reloads again after the window has passed", async () => {
    const { d, reloads } = deps(200_000, { "evalscope-studio.stale-build-reload": "100000" });
    void loadPage(missingChunk, d);
    await new Promise((r) => setTimeout(r, 10));
    expect(reloads).toEqual([200_000]);
  });

  it("rethrows when session storage is unavailable or refuses writes", async () => {
    const none = { ...deps(100_000).d, storage: null };
    await expect(loadPage(missingChunk, none)).rejects.toThrow();
    const full = deps(100_000).d;
    full.storage = {
      getItem: () => null,
      setItem: () => {
        throw new Error("quota");
      },
    };
    await expect(loadPage(missingChunk, full)).rejects.toThrow(/dynamically imported module/);
  });
});
