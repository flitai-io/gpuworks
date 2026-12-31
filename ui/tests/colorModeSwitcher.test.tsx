import React from "react";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import { createI18n, dom } from "./helpers/dom.ts";
import { I18nextProvider } from "react-i18next";

// The system's theme, changed by a test the way the operating system would.
let systemDark = false;
const systemListeners = new Set<() => void>();
Object.defineProperty(dom.window, "matchMedia", { configurable: true, value: () => ({
  get matches() { return systemDark; }, addListener() {}, removeListener() {},
  addEventListener: (_: string, listener: () => void) => { systemListeners.add(listener); }, removeEventListener() {}, dispatchEvent: () => false,
}) });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });

const { act, cleanup, render, screen } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { default: ColorModeSwitcher } = await import("../src/components/ColorModeSwitcher.tsx");
const { setColorPreference, setPlatformMode, useColorMode, withLightMode, previewColorMode, useIsPreviewingColorMode } = await import("../src/theme/colorMode.ts");
const { BrandMark, DEFAULT_LOGO, DEFAULT_LOGO_DARK } = await import("../src/branding.tsx");

const root = document.documentElement;
const shown = () => [root.dataset.theme, root.classList.contains("dark"), root.classList.contains("light"), root.style.colorScheme];
const DARK = ["dark", true, false, "dark"], LIGHT = ["light", false, true, "light"];
const Mode = () => <output>{useColorMode()}</output>;

afterEach(() => {
  cleanup();
  systemDark = false;
  setColorPreference("light");
});

for (const light of [false, true]) {
  test(`a person switches the theme and the choice is kept (light=${light})`, async () => {
    const { i18n, locale } = await createI18n(["colorMode"], "zh");
    const text = locale.colorMode;
    const user = userEvent.setup();
    render(<I18nextProvider i18n={i18n}><ColorModeSwitcher light={light} /><Mode /></I18nextProvider>);
    assert.equal(screen.getByRole("status").textContent, "light", "light until someone chooses");
    await user.click(screen.getByRole("button", { name: text.switch }));
    assert.equal((await screen.findByRole("menuitemradio", { name: text.light })).getAttribute("aria-checked"), "true");
    await user.click(screen.getByRole("menuitemradio", { name: text.dark }));
    assert.deepEqual(shown(), DARK);
    assert.equal(screen.getByRole("status").textContent, "dark");
    assert.equal(localStorage.getItem("gpuworks.theme"), "dark");
  });
}

test("following the system changes with it; a fixed choice does not", async () => {
  render(<Mode />);
  act(() => setColorPreference("system"));
  assert.deepEqual(shown(), LIGHT);
  systemDark = true;
  act(() => systemListeners.forEach((listener) => listener()));
  assert.deepEqual(shown(), DARK);
  act(() => setColorPreference("light"));
  assert.deepEqual(shown(), LIGHT);
});

test("another tab's choice applies here; an unknown value means light", () => {
  const changed = (value: string) => {
    localStorage.setItem("gpuworks.theme", value);
    act(() => { window.dispatchEvent(new dom.window.StorageEvent("storage", { key: "gpuworks.theme", newValue: value })); });
  };
  changed("dark");
  assert.deepEqual(shown(), DARK);
  changed("sepia");
  assert.deepEqual(shown(), LIGHT);
});

test("another tab's platform default applies here only without a personal choice", () => {
  const changed = (value: string) => {
    localStorage.setItem("gpuworks.theme-default", value);
    act(() => { window.dispatchEvent(new dom.window.StorageEvent("storage", { key: "gpuworks.theme-default", newValue: value })); });
  };
  changed("dark");
  assert.deepEqual(shown(), LIGHT, "the personal choice wins");
  act(() => setPlatformMode("light", true));
  changed("dark");
  assert.deepEqual(shown(), DARK);
  act(() => setPlatformMode("light"));
});

test("a quick second switch keeps transitions off for its own two frames", (t) => {
  const frames: (() => void)[] = [];
  t.mock.method(window, "requestAnimationFrame", (run: () => void) => frames.push(run));
  const nextFrame = async () => { frames.splice(0).forEach((run) => run()); await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); };
  const off = () => root.classList.contains("theme-switching");
  return (async () => {
    setColorPreference("dark");
    await nextFrame();
    setColorPreference("light");
    await nextFrame();
    assert.equal(off(), true);
    await nextFrame();
    assert.equal(off(), false);
  })();
});

test("a report is made in the light theme within one task, and the page returns to its own, also after a failure", async () => {
  render(<Mode />);
  act(() => setColorPreference("dark"));
  // No await and no act: what run reads must already be rendered, and nothing may be left for a later task.
  const seen = withLightMode(() => shown());
  assert.deepEqual(seen, LIGHT);
  assert.deepEqual(shown(), DARK);
  assert.equal(localStorage.getItem("gpuworks.theme"), "dark", "the choice itself is untouched");
  assert.throws(() => withLightMode(() => { throw new Error("too large"); }), /too large/);
  assert.deepEqual(shown(), DARK);
});

test("the wordmark and paired logos follow the mode while single artwork stays unchanged", () => {
  render(<><BrandMark logo="" label="GPUWorks" /><BrandMark logo="day" logoDark="night" label="Pair" /><BrandMark logo="data:image/png;base64,AA==" label="Custom" /></>);
  const pair = screen.getByRole("img", { name: "Pair" });
  assert.equal(pair.getAttribute("src"), "day");
  const builtIn = screen.getByRole("img", { name: "GPUWorks" });
  const custom = screen.getByRole("img", { name: "Custom" });
  assert.ok(builtIn.closest(".app-wordmark"));
  assert.equal(custom.closest(".app-wordmark"), null, "custom artwork never receives the themed mark");
  assert.equal(builtIn.getAttribute("src"), DEFAULT_LOGO);
  act(() => setColorPreference("dark"));
  assert.equal(pair.getAttribute("src"), "night");
  assert.equal(builtIn.getAttribute("src"), DEFAULT_LOGO_DARK);
  assert.equal(builtIn.classList.contains("is-custom"), false);
  assert.equal(custom.getAttribute("src"), "data:image/png;base64,AA==");
  assert.equal(custom.classList.contains("is-custom"), true);
  assert.equal(custom.closest(".app-wordmark"), null);
});

for (const clearAll of [false, true]) {
  test(`clearing another tab's personal choice keeps the preview (clearAll=${clearAll})`, () => {
    const Preview = () => <output>{String(useIsPreviewingColorMode())}</output>;
    render(<Preview />);
    act(() => { setPlatformMode("light"); setColorPreference("light"); previewColorMode("dark"); });
    act(() => {
      if (clearAll) localStorage.clear();
      else localStorage.removeItem("gpuworks.theme");
      window.dispatchEvent(new dom.window.StorageEvent("storage", { key: clearAll ? null : "gpuworks.theme" }));
    });
    assert.deepEqual(shown(), DARK);
    assert.equal(screen.getByRole("status").textContent, "true");
    act(() => {
      localStorage.setItem("gpuworks.theme-default", "dark");
      window.dispatchEvent(new dom.window.StorageEvent("storage", { key: "gpuworks.theme-default", newValue: "dark" }));
      previewColorMode();
    });
    assert.deepEqual(shown(), DARK, "ending the preview uses the newly saved default");
    act(() => setPlatformMode("light"));
  });
}

test("a new personal choice from another tab ends the preview", () => {
  const Preview = () => <output>{String(useIsPreviewingColorMode())}</output>;
  render(<Preview />);
  act(() => previewColorMode("dark"));
  act(() => {
    localStorage.setItem("gpuworks.theme", "light");
    window.dispatchEvent(new dom.window.StorageEvent("storage", { key: "gpuworks.theme", newValue: "light" }));
  });
  assert.deepEqual(shown(), LIGHT);
  assert.equal(screen.getByRole("status").textContent, "false");
});
