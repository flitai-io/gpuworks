import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { JSDOM } from "jsdom";

// What the console adds to every address it builds into an app: lang, theme
// and tz, each only when the address does not already carry that name (a
// page's own declared parameter wins; a key is never repeated).

const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://console.example:8800/apps" });
for (const name of ["window", "document", "navigator", "localStorage"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
const entry = await import("../src/pages/apps/appEntry.ts");
const root = dom.window.document.documentElement;
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const tz = encodeURIComponent(zone);
afterEach(() => { delete root.dataset.theme; root.classList.remove("dark"); });

test("the theme is light unless the console is drawn dark, by attribute or class", () => {
  assert.equal(entry.consoleTheme(), "light");
  root.dataset.theme = "dark";
  assert.equal(entry.consoleTheme(), "dark");
  delete root.dataset.theme;
  root.classList.add("dark");
  assert.equal(entry.consoleTheme(), "dark");
  root.dataset.theme = "light";
  root.classList.remove("dark");
  assert.equal(entry.consoleTheme(), "light");
});

test("the parameters are the language (zh or en), the theme and the browser's time zone", () => {
  assert.deepEqual(entry.embedParams("zh-CN"), [["lang", "zh"], ["theme", "light"], ["tz", zone]]);
  root.dataset.theme = "dark";
  assert.deepEqual(entry.embedParams("fr"), [["lang", "en"], ["theme", "dark"], ["tz", zone]]);
});

test("a path-mode address carries all three after the page's query", () => {
  assert.equal(entry.pathEntryURL("/app/demo/", "en", "/run", "id=1"), `/app/demo/run?id=1&lang=en&theme=light&tz=${tz}`);
});

test("a ticket address keeps its ticket and adds all three", () => {
  assert.equal(entry.ticketEntryURL("http://h:28801/?ticket=t1", "zh", "/run", "id=1"), `http://h:28801/run?ticket=t1&id=1&lang=zh&theme=light&tz=${tz}`);
});

test("a name the page's query already has is not added again, and the page's value stays", () => {
  assert.equal(entry.pathEntryURL("/app/demo/", "en", undefined, "theme=solar&tz=Mars%2FOlympus"), "/app/demo/?theme=solar&tz=Mars%2FOlympus&lang=en");
  assert.equal(entry.ticketEntryURL("http://h:28801/?ticket=t1", "en", "/run", "theme=solar"), `http://h:28801/run?ticket=t1&theme=solar&lang=en&tz=${tz}`);
});
