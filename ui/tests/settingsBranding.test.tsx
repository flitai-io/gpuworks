import { checkSettingsHelp } from "./helpers/settingsHelp.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { runInNewContext } from "node:vm";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";

const closeChannels = trackMessageChannels();
const { i18n, locale } = await createI18n(["settings", "colorMode"]);
Object.defineProperty(globalThis, "localStorage", { value: window.localStorage, configurable: true });
// user-event needs CSS.escape for arrow navigation in a radio group.
(window as unknown as { CSS?: unknown }).CSS ??= { escape: (value: string) => value.replace(/[^\w-]/g, (char) => `\\${char}`) };
const { FeedbackHost } = await import("../src/ui-kit/feedback");
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, Route, Routes } = await import("react-router-dom");
const apiModule = await import("../src/api.ts");
const { APIError } = await import("../src/apiError.ts");
const branding = await import("../src/branding.tsx");
const { FULL_CROP, isFullCrop, LogoError, LOGO_MAX_EDGE, prepareLogo, squareCrop } = await import("../src/brandingLogo.ts");
const { default: BrandingCard } = await import("../src/pages/settings/BrandingCard.tsx");
const settingsPage = await import("../src/pages/SettingsPage.tsx");
const b = locale.settings.branding as Record<string, any>;

type Branding = import("../src/api.ts").Branding;
const EMPTY: Branding = { product_name: "", console_title: "", login_description: "", logo: "", logo_dark: "", theme_mode: "", theme_color: "" };
const options = { theme_modes: ["light", "dark", "system"], theme_colors: ["sky", "amber", "cinnabar"] };
const original = { settings: apiModule.api.settings, brandingOptions: apiModule.api.brandingOptions, branding: apiModule.api.branding, updateBranding: apiModule.api.updateBranding, me: apiModule.api.me };

function stub({ role = "admin", load = async () => EMPTY }: { role?: string; load?: () => Promise<Branding> } = {}) {
  const updates: Partial<Branding>[] = [];
  let saveError: Error | null = null;
  apiModule.api.me = (async () => ({ id: 1, username: role, role })) as typeof apiModule.api.me;
  apiModule.api.brandingOptions = async () => options;
  let stored = EMPTY;
  apiModule.api.branding = async () => (stored = await load());
  apiModule.api.updateBranding = async (body) => {
    updates.push(body);
    if (saveError) throw saveError;
    stored = { ...stored, ...body, product_name: (body.product_name ?? stored.product_name).trim() };
    return stored;
  };
  return { updates, failSaveWith: (error: Error) => { saveError = error; } };
}

// ShellBrand reads the shared branding the way the sidebar does.
function ShellBrand() {
  const { productName, consoleTitle } = branding.useBranding();
  return <output aria-label="shell">{productName}|{consoleTitle}</output>;
}

function renderCard() {
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><FeedbackHost /><BrandingCard /><ShellBrand /></I18nextProvider>);
  return user;
}
const saveButton = () => screen.getByRole("button", { name: locale.settings.common.save }) as HTMLButtonElement;
const productInput = () => screen.getByPlaceholderText("GPUWorks") as HTMLInputElement;

afterEach(() => {
  cleanup();
  Object.assign(apiModule.api, original);
  branding.resetBrandingForTest();
  delete document.documentElement.dataset.themeColor;
  window.localStorage.clear();
  window.dispatchEvent(new window.StorageEvent("storage"));
});
after(() => closeChannels());

test("an admin sets a product name and header title; the shell follows the save", async () => {
  const api = stub();
  const user = renderCard();
  await waitFor(() => assert.equal(saveButton().disabled, false));
  await checkSettingsHelp(user, i18n.t("common:helpTip.label"), b.logoHint, b.logoHelp);
  // A fresh deployment has no top bar title: the logo stands alone.
  assert.equal(screen.getByRole("status", { name: "shell" }).textContent, "GPUWorks|");
  await user.type(productInput(), "Old");
  await user.click(screen.getByRole("button", { name: locale.common.picker.clear }));
  await user.keyboard("Acme AI");
  const title = screen.getByPlaceholderText(b.consoleTitlePlaceholder);
  await user.type(title, "Old");
  await user.click(screen.getAllByRole("button", { name: locale.common.picker.clear })[0]);
  await user.keyboard("Acme 算力平台");
  await user.type(screen.getByPlaceholderText(locale.common.branding.defaultLoginDescription), "first{Enter}second");
  assert.equal(api.updates.length, 0, "typing alone does not save");
  await user.click(saveButton());
  await waitFor(() => assert.deepEqual(api.updates, [{ product_name: "Acme AI", console_title: "Acme 算力平台", login_description: "first\nsecond" }]));
  assert.ok(await screen.findByText(b.saved));
  assert.equal(screen.getByRole("status", { name: "shell" }).textContent, "Acme AI|Acme 算力平台");
});

test("the top bar title comes before the browser and sign-in title, whose other uses are in its help", async () => {
  stub();
  const user = renderCard();
  await waitFor(() => assert.equal(saveButton().disabled, false));
  const names = screen.getAllByRole("textbox").map((input) => (input as HTMLInputElement).labels?.[0]?.textContent);
  assert.deepEqual(names, [b.consoleTitle, b.productName, b.loginDescription]);
  const row = screen.getByText(b.productName).parentElement!;
  await user.hover(within(row).getByRole("button", { name: i18n.t("common:helpTip.label") }));
  await waitFor(() => assert.ok(screen.getAllByRole("tooltip").some((tip) => tip.textContent === b.productNameHelp)));
});

test("a stored logo shows in the preview and restoring the default clears it", async () => {
  const logo = "data:image/png;base64,AA==";
  const api = stub({ load: async () => ({ ...EMPTY, product_name: "Acme", logo, logo_dark: "night" }) });
  const { container } = render(<I18nextProvider i18n={i18n}><FeedbackHost /><BrandingCard /></I18nextProvider>);
  const user = userEvent.setup();
  await waitFor(() => assert.equal(container.querySelector(".branding-logo-preview img")?.getAttribute("src"), logo));
  assert.equal(productInput().value, "Acme");
  await waitFor(() => assert.equal(saveButton().disabled, false));
  await user.click(screen.getByRole("button", { name: b.restoreDefault }));
  assert.equal(container.querySelector(".branding-logo-preview img")?.getAttribute("src"), branding.DEFAULT_LOGO);
  assert.equal(screen.queryByRole("button", { name: b.restoreDefault }), null);
  await user.click(saveButton());
  await waitFor(() => assert.equal(api.updates[0]?.logo, ""));
  assert.deepEqual(api.updates, [{ logo: "", logo_dark: "" }]);
});

test("removing dark artwork previews the fallback only in the header until saved", async () => {
  const logo = "data:image/png;base64,AA==", dark = "data:image/png;base64,AQ==";
  const api = stub({ load: async () => ({ ...EMPTY, logo, logo_dark: dark, theme_mode: "dark" }) });
  const view = (open: boolean) => <I18nextProvider i18n={i18n}>
    <branding.HeaderBrandMark />{open && <BrandingCard />}
  </I18nextProvider>;
  const { rerender } = render(view(true));
  const header = () => screen.getByRole("img", { name: "GPUWorks" }).getAttribute("src");
  await waitFor(() => assert.equal(header(), dark));
  const user = userEvent.setup();
  await user.click(await screen.findByRole("button", { name: b.removeLogo }));
  assert.equal(header(), logo);
  assert.ok(screen.getByRole("button", { name: b.uploadDarkLogo }));
  assert.equal(api.updates.length, 0);
  rerender(view(false));
  assert.equal(header(), dark);
  rerender(view(true));
  await user.click(await screen.findByRole("button", { name: b.removeLogo }));
  await user.click(saveButton());
  await waitFor(() => assert.deepEqual(api.updates, [{ logo_dark: "" }]));
  rerender(view(false));
  assert.equal(header(), logo);
});

// The server clears the dark logo when a new light one arrives without it.
test("uploading the same dark logo again after replacing the light one saves both", async (t) => {
  Object.assign(URL, { createObjectURL: () => "blob:test/logo", revokeObjectURL: () => {} });
  // jsdom's reader is not a global here and refuses Node's Blob.
  const reader = Object.getOwnPropertyDescriptor(globalThis, "FileReader");
  Object.defineProperty(globalThis, "FileReader", { configurable: true, value: class {
    result = "";
    onload?: () => void;
    readAsDataURL(blob: Blob) {
      void blob.text().then((text) => { this.result = `data:${blob.type};base64,${window.btoa(text)}`; this.onload?.(); });
    }
  } });
  t.after(() => { if (reader) Object.defineProperty(globalThis, "FileReader", reader); else delete (globalThis as { FileReader?: unknown }).FileReader; });
  const svg = (fill: string) => `<svg xmlns="http://www.w3.org/2000/svg" fill="${fill}"/>`;
  const url = (fill: string) => `data:image/svg+xml;base64,${window.btoa(svg(fill))}`;
  const api = stub({ load: async () => ({ ...EMPTY, logo: url("red"), logo_dark: url("white") }) });
  const user = userEvent.setup();
  const { container } = render(<I18nextProvider i18n={i18n}><BrandingCard /></I18nextProvider>);
  const preview = (mode: string) => container.querySelector(`[data-logo-mode=${mode}] img`)?.getAttribute("src");
  const replace = async (button: string, fill: string, mode: string) => {
    await user.click(await screen.findByRole("button", { name: button }));
    await user.upload(container.querySelector("input[type=file]") as HTMLInputElement, new File([svg(fill)], "logo.svg", { type: "image/svg+xml" }));
    const image = await screen.findByAltText(b.crop.image);
    const dialog = screen.getByRole("dialog");
    assert.equal(dialog.querySelector(".logo-crop-stage")?.getAttribute("data-logo-mode"), mode);
    fireEvent.load(image);
    await user.click(within(dialog).getByRole("button", { name: b.crop.confirm }));
    await waitFor(() => assert.equal(preview(mode), url(fill)));
    await waitFor(() => assert.equal(Boolean(screen.queryByRole("dialog")), false));
  };
  await replace(b.replaceLightLogo, "blue", "light");
  assert.equal(preview("dark"), url("blue"), "a new light logo drops the dark one");
  await replace(b.uploadDarkLogo, "white", "dark");
  await user.click(saveButton());
  await waitFor(() => assert.deepEqual(api.updates, [{ logo: url("blue"), logo_dark: url("white") }]));
});

test("a theme colour previews immediately, and the default is saved as no choice", async () => {
  const api = stub();
  const user = renderCard();
  const color = (id: string) => screen.findByRole("radio", { name: b.themeColors[id] }) as Promise<HTMLInputElement>;
  assert.equal((await color("sky")).checked, true, "the first is the default");
  await waitFor(() => assert.equal(saveButton().disabled, false));
  await user.click(await color("amber"));
  assert.equal(document.documentElement.dataset.themeColor, "amber", "choosing previews the colour");
  assert.equal(localStorage.getItem("gpuworks.theme-color"), null);
  assert.ok(screen.getByText(b.previewing));
  await user.click(saveButton());
  await waitFor(() => assert.ok(!screen.queryByText(b.previewing)));
  assert.equal(document.documentElement.dataset.themeColor, "amber");
  assert.equal(window.localStorage.getItem("gpuworks.theme-color"), "amber", "the next page opens in it");
  await user.click(await color("sky"));
  await user.click(saveButton());
  await waitFor(() => assert.equal(document.documentElement.dataset.themeColor, undefined));
  assert.equal(window.localStorage.getItem("gpuworks.theme-color"), null);
  assert.deepEqual(api.updates.map((update) => [update.theme_color, "theme_colors" in update]), [["amber", false], ["", false]]);
});

test("only known swatches appear in the named group and arrows follow server order", async () => {
  stub({ load: async () => ({ ...EMPTY, theme_color: "constructor" }) });
  apiModule.api.brandingOptions = async () => ({ ...options, theme_colors: ["sky", "constructor", "iris", "amber"] });
  const user = renderCard();
  await waitFor(() => assert.equal(saveButton().disabled, false));
  const group = within(screen.getByRole("radiogroup", { name: b.themeColor }));
  assert.equal(group.getAllByRole("radio").length, 3);
  assert.equal(document.documentElement.dataset.themeColor, undefined);
  assert.equal(window.localStorage.getItem("gpuworks.theme-color"), null);
  group.getByRole("radio", { name: b.themeColors.sky, checked: true }).focus();
  await user.keyboard("{ArrowRight}");
  assert.equal(document.activeElement, group.getByRole("radio", { name: b.themeColors.iris, checked: true }));
  assert.equal(document.documentElement.dataset.themeColor, "iris");
  assert.equal(localStorage.getItem("gpuworks.theme-color"), null);
});

test("the top bar overrides a preview without editing the draft, and only saving a new mode clears it", async () => {
  const api = stub();
  const { default: Switcher } = await import("../src/components/ColorModeSwitcher.tsx");
  const user = renderCard();
  render(<I18nextProvider i18n={i18n}><Switcher /></I18nextProvider>);
  await waitFor(() => assert.equal(saveButton().disabled, false));
  const dark = screen.getByRole("radio", { name: locale.colorMode.dark }) as HTMLInputElement;
  await user.click(dark);
  assert.equal(document.documentElement.dataset.theme, "dark");
  assert.equal(localStorage.getItem("gpuworks.theme"), null);
  await user.click(screen.getByRole("button", { name: locale.colorMode.switch }));
  const light = await screen.findByRole("menuitemradio", { name: locale.colorMode.light });
  assert.equal(light.getAttribute("aria-checked"), "true", "the top bar shows the saved preference during preview");
  assert.ok(screen.getByText(b.previewing));
  await user.click(light);
  assert.ok(!screen.queryByText(b.previewing));
  await user.click(screen.getByRole("radio", { name: b.themeColors.amber }));
  assert.ok(screen.getByText(b.previewing));
  assert.equal(dark.checked, true);
  assert.equal(document.documentElement.dataset.theme, "light");
  assert.equal(localStorage.getItem("gpuworks.theme"), "light");
  await user.click(saveButton());
  await waitFor(() => assert.ok(!screen.queryByText(b.previewing)));
  assert.equal(api.updates[0].theme_mode, "dark");
  assert.equal("theme_modes" in api.updates[0], false);
  assert.equal(localStorage.getItem("gpuworks.theme"), null);
  assert.equal(localStorage.getItem("gpuworks.theme-default"), "dark");
  assert.equal(document.documentElement.dataset.theme, "dark");
  cleanup();
  assert.equal(document.documentElement.dataset.theme, "dark");
});

test("a personal choice takes precedence on load and after a colour-only save", async () => {
  const { setColorPreference } = await import("../src/theme/colorMode.ts");
  setColorPreference("light");
  stub({ load: async () => ({ ...EMPTY, theme_mode: "dark" }) });
  const user = renderCard();
  await waitFor(() => assert.equal(saveButton().disabled, false));
  assert.equal(document.documentElement.dataset.theme, "light");
  await user.click(screen.getByRole("radio", { name: b.themeColors.amber }));
  await user.click(saveButton());
  await waitFor(() => assert.ok(!screen.queryByText(b.previewing)));
  assert.equal(localStorage.getItem("gpuworks.theme"), "light");
  assert.equal(localStorage.getItem("gpuworks.theme-default"), "dark");
  assert.equal(document.documentElement.dataset.theme, "light");
});

test("appearance and text stay locked until the submitted branding returns", async () => {
  const initial = { ...EMPTY, product_name: "A", console_title: "B", login_description: "C" };
  stub({ load: async () => initial });
  let finish!: (saved: Branding) => void;
  apiModule.api.updateBranding = () => new Promise((resolve) => { finish = resolve; });
  const user = renderCard();
  await waitFor(() => assert.equal(saveButton().disabled, false));
  await user.click(screen.getByRole("radio", { name: b.themeColors.amber }));
  await user.click(saveButton());
  for (const radio of screen.getAllByRole("radio")) assert.ok(radio.matches(":disabled"));
  await user.click(screen.getByRole("radio", { name: b.themeColors.cinnabar }));
  assert.equal(document.documentElement.dataset.themeColor, "amber");
  const fields = screen.getAllByRole("textbox") as HTMLInputElement[];
  assert.equal(fields.length, 3);
  for (const field of fields) {
    assert.ok(field.disabled);
    await user.type(field, "late");
  }
  const clears = screen.getAllByRole("button", { name: locale.common.picker.clear });
  assert.equal(clears.length, 2);
  for (const clear of clears) assert.ok(clear.matches(":disabled"));
  assert.deepEqual(fields.map((field) => field.value), ["B", "A", "C"]);
  finish({ ...initial, theme_color: "amber" });
  await waitFor(() => assert.ok(!screen.queryByText(b.previewing)));
  for (const control of [...screen.getAllByRole("radio"), ...fields, ...clears]) assert.ok(!control.matches(":disabled"));
});

test("a failed colour cache read leaves the chosen mode intact and a failed write still applies the colour", () => {
  const boot = readFileSync(new URL("../index.html", import.meta.url), "utf8").match(/<script>([\s\S]*?)<\/script>/)?.[1];
  assert.ok(boot);
  const root = { dataset: {} as Record<string, string>, classList: { toggle() {} }, style: {} };
  runInNewContext(boot, { document: { documentElement: root }, localStorage: { getItem(key: string) {
    if (key === "gpuworks.theme") return "dark";
    throw new Error("unavailable");
  } } });
  assert.equal(root.dataset.theme, "dark");
  Object.defineProperty(globalThis, "localStorage", { configurable: true, get() { throw new Error("unavailable"); } });
  try {
    branding.setBranding({ ...EMPTY, theme_color: "iris" });
    assert.equal(document.documentElement.dataset.themeColor, "iris");
    branding.setBranding(EMPTY);
    assert.equal(document.documentElement.dataset.themeColor, undefined);
  } finally {
    Object.defineProperty(globalThis, "localStorage", { configurable: true, value: window.localStorage });
  }
});

test("a non-admin sees the branding read-only", async () => {
  const api = stub({ role: "member", load: async () => ({ ...EMPTY, product_name: "Acme" }) });
  renderCard();
  assert.ok(await screen.findByText(b.adminOnly));
  await waitFor(() => assert.equal(productInput().value, "Acme"));
  assert.equal(saveButton().disabled, true);
  assert.equal(productInput().disabled, true);
  assert.equal((screen.getByRole("radio", { name: b.themeColors.amber }) as HTMLInputElement).matches(":disabled"), true);
  for (const radio of screen.getAllByRole("radio")) assert.ok(radio.matches(":disabled"));
  assert.equal(api.updates.length, 0);
});

test("a load failure offers a retry and a refused save keeps the draft", async () => {
  localStorage.setItem("gpuworks.theme-color", "iris");
  const boot = readFileSync(new URL("../index.html", import.meta.url), "utf8").match(/<script>([\s\S]*?)<\/script>/)?.[1];
  assert.ok(boot);
  runInNewContext(boot, { document, localStorage });
  let fail = true;
  const api = stub({ load: async () => { if (fail) throw new Error("offline"); return { ...EMPTY, theme_color: "amber" }; } });
  const user = renderCard();
  const alert = (await screen.findByText("offline")).closest('[data-slot="alert"]') as HTMLElement;
  assert.ok(alert, "the failure shows as an alert");
  assert.equal(saveButton().disabled, true, "nothing to save before the branding is known");
  await branding.loadBranding();
  assert.equal(document.documentElement.dataset.themeColor, "iris");
  assert.equal(localStorage.getItem("gpuworks.theme-color"), "iris");
  fail = false;
  await user.click(within(alert).getByRole("button", { name: locale.common.actions.retry }));
  await waitFor(() => assert.equal(saveButton().disabled, false));
  assert.equal(document.documentElement.dataset.themeColor, "amber");
  api.failSaveWith(new APIError("FIELD_INVALID", { field: "logo", detail: "logo: image is larger than 128 KiB" }, "logo: image is larger than 128 KiB", 400));
  await user.click(screen.getByRole("radio", { name: locale.colorMode.dark }));
  await user.click(screen.getByRole("radio", { name: b.themeColors.cinnabar }));
  await user.type(productInput(), "Acme");
  await user.click(saveButton());
  assert.ok(await screen.findByText(/image is larger than 128 KiB/));
  assert.equal(productInput().value, "Acme");
  assert.equal(document.documentElement.dataset.theme, "dark");
  assert.equal(document.documentElement.dataset.themeColor, "cinnabar");
  assert.equal(localStorage.getItem("gpuworks.theme-default"), "light");
  assert.equal(localStorage.getItem("gpuworks.theme-color"), "amber");
  assert.ok(screen.getByText(b.previewing));
  assert.equal(screen.getByRole("status", { name: "shell" }).textContent?.startsWith("GPUWorks|"), true, "a refused save does not change the shell");
  cleanup();
  assert.equal(document.documentElement.dataset.theme, "light");
  assert.equal(document.documentElement.dataset.themeColor, "amber");
});

test("choosing an image opens the crop dialog; a non-image is refused", async () => {
  Object.assign(URL, { createObjectURL: () => "blob:test/logo", revokeObjectURL: () => {} });
  stub();
  const user = userEvent.setup({ applyAccept: false });
  const { container } = render(<I18nextProvider i18n={i18n}><FeedbackHost /><BrandingCard /></I18nextProvider>);
  await waitFor(() => assert.equal(saveButton().disabled, false));
  // The upload control replaces its input after every pick; query it afresh.
  const input = () => container.querySelector("input[type=file]") as HTMLInputElement;
  await user.upload(input(), new File(["<html>"], "page.html", { type: "text/html" }));
  assert.ok(await screen.findByText(b.logoError.notImage));
  assert.equal(Boolean(screen.queryByText(b.crop.title)), false);
  await user.upload(input(), new File([new Uint8Array(4)], "logo.png", { type: "image/png" }));
  assert.ok(await screen.findByText(b.crop.title));
  assert.equal(screen.getByAltText(b.crop.image).getAttribute("src"), "blob:test/logo");
  await user.click(screen.getByRole("button", { name: locale.settings.common.cancel }));
  assert.equal(container.querySelector(".branding-logo-preview img")?.getAttribute("src"), branding.DEFAULT_LOGO, "cancelling keeps the current logo");
});

// prepareLogo, with a codec that records what it was asked to produce.
function codec(sizes: Record<string, number>, failRaster = false) {
  const calls: string[] = [];
  const crops: import("../src/brandingLogo.ts").LogoCrop[] = [];
  return {
    calls,
    crops,
    codec: {
      dataURL: async (blob: Blob) => `data:${blob.type};base64,${blob.size}`,
      rasterize: async (_file: Blob, crop: import("../src/brandingLogo.ts").LogoCrop, edge: number, type: string, quality?: number) => {
        const key = `${edge} ${type}${quality ? ` ${quality}` : ""}`;
        calls.push(key);
        crops.push(crop);
        if (failRaster) throw new Error("cannot decode");
        return new Blob([new Uint8Array(sizes[key] ?? sizes.default ?? 10)], { type });
      },
    },
  };
}
const file = (type: string, size: number) => new File([new Uint8Array(size)], "logo", { type });
const LIMIT = branding.BRANDING_LOGO_MAX_BYTES;

test("a small SVG logo is kept as is, without rasterizing", async () => {
  const c = codec({});
  assert.equal(await prepareLogo(file("image/svg+xml", 500), FULL_CROP, c.codec), "data:image/svg+xml;base64,500");
  assert.deepEqual(c.calls, []);
});

test("a raster logo is scaled to the edge limit as PNG when that fits", async () => {
  const c = codec({ default: 2000 });
  assert.equal(await prepareLogo(file("image/jpeg", 5 << 20), FULL_CROP, c.codec), "data:image/png;base64,2000");
  assert.deepEqual(c.calls, [`${LOGO_MAX_EDGE} image/png`]);
});

test("a logo too large as PNG falls back to WebP, then to a smaller edge", async () => {
  const c = codec({ default: LIMIT + 1, "128 image/webp 0.9": 900 });
  assert.equal(await prepareLogo(file("image/png", 1 << 20), FULL_CROP, c.codec), "data:image/webp;base64,900");
  assert.deepEqual(c.calls, ["256 image/png", "256 image/webp 0.9", "256 image/webp 0.75", "128 image/png", "128 image/webp 0.9"]);
  // A large SVG is rasterized like any other image.
  const svg = codec({ default: 700 });
  assert.equal(await prepareLogo(file("image/svg+xml", LIMIT + 1), FULL_CROP, svg.codec), "data:image/png;base64,700");
});

test("a crop reaches the rasterizer, and a cropped SVG is rasterized", async () => {
  const crop = { x: 0.25, y: 0, width: 0.5, height: 1 };
  const c = codec({ default: 500 });
  assert.equal(await prepareLogo(file("image/svg+xml", 500), crop, c.codec), "data:image/png;base64,500");
  assert.deepEqual(c.crops, [crop]);
  const full = codec({});
  await prepareLogo(file("image/svg+xml", 500), { x: 0.0001, y: 0, width: 0.9999, height: 1 }, full.codec);
  assert.deepEqual(full.calls, [], "a selection a rounding error short of the whole image counts as uncropped");
});

test("squareCrop centers the largest square; isFullCrop tolerates rounding", () => {
  assert.deepEqual(squareCrop(400, 100), { x: 0.375, y: 0, width: 0.25, height: 1 });
  assert.deepEqual(squareCrop(100, 200), { x: 0, y: 0.25, width: 1, height: 0.5 });
  assert.deepEqual(squareCrop(50, 50), { x: 0, y: 0, width: 1, height: 1 });
  assert.deepEqual(squareCrop(0, 10), FULL_CROP);
  assert.equal(isFullCrop(FULL_CROP), true);
  assert.equal(isFullCrop({ x: 0, y: 0, width: 0.9, height: 1 }), false);
});

test("prepareLogo rejects non-images, undecodable images and images that never fit", async () => {
  await assert.rejects(prepareLogo(file("text/html", 10), FULL_CROP, codec({}).codec), (e) => e instanceof LogoError && e.reason === "notImage");
  await assert.rejects(prepareLogo(file("image/png", 10), FULL_CROP, codec({}, true).codec), (e) => e instanceof LogoError && e.reason === "unreadable");
  const huge = codec({ default: LIMIT + 1 });
  await assert.rejects(prepareLogo(file("image/png", 10), FULL_CROP, huge.codec), (e) => e instanceof LogoError && e.reason === "tooLarge");
  assert.equal(huge.calls.length, 9, "every edge and encoding was tried");
});

test("a fragment selects a settings category and tab: its own key or a card it holds", () => {
  const { settingsTabFor } = settingsPage;
  assert.equal(settingsTabFor(""), "general");
  assert.equal(settingsTabFor("#nonsense"), "general");
  assert.equal(settingsTabFor("#branding"), "general");
  assert.equal(settingsTabFor("#experience"), "general");
  assert.equal(settingsTabFor("#updates"), "updates");
  assert.equal(settingsTabFor("#listen"), "access");
  assert.equal(settingsTabFor("#security"), "access");
  assert.equal(settingsTabFor("#outbound-policy"), "access");
  assert.equal(settingsTabFor("#telemetry"), "integrations");
  assert.equal(settingsTabFor("#pull-proxies"), "pull");
  assert.equal(settingsTabFor("#marketplace"), "general");
  assert.equal(settingsTabFor("#template-repository"), "general");
  assert.equal(settingsTabFor("#sync-groups"), "sync");
  assert.equal(settingsTabFor("#ssh-key"), "access");
  assert.equal(settingsTabFor("#orphan-cleanup"), "inference");
  // Fragments of places that moved open where they are now.
  assert.equal(settingsTabFor("#pull-settings"), "pull");
  assert.equal(settingsTabFor("#nodes"), "inference");
  assert.equal(settingsTabFor("#deployment"), "inference");
  assert.equal(settingsTabFor("#data-retention"), "data");
  assert.equal(settingsTabFor("#diagnostics"), "diagnostics");
  assert.equal(settingsTabFor("#background-debug-settings"), "diagnostics");
  assert.equal(settingsTabFor("#diagnostics-bundle"), "diagnostics");
  assert.equal(settingsTabFor("#timed-debug"), "diagnostics");
  const categories = [
    { key: "general", anchors: ["branding"] },
    { key: "pull", anchors: [], tabs: [{ key: "pull-rules", anchors: ["rule-card"] }, { key: "pull-proxies", anchors: ["proxy-card"] }] },
  ];
  const place = (hash: string) => { const found = settingsPage.settingsPlaceFor(hash, categories); return [found.category.key, found.tab]; };
  assert.deepEqual(place("#pull"), ["pull", "pull-rules"], "a category opens on its first tab");
  assert.deepEqual(place("#pull-proxies"), ["pull", "pull-proxies"], "a tab's key opens it");
  assert.deepEqual(place("#proxy-card"), ["pull", "pull-proxies"], "a card opens the tab that holds it");
  assert.deepEqual(place("#pull-settings"), ["pull", "pull-rules"], "a fragment of a place that moved opens where it is now");
  assert.deepEqual(place("#branding"), ["general", undefined]);
});

test("the settings page opens on General, lists its categories in groups and switches by click and keyboard", async () => {
  stub();
  const restoreSettings = apiModule.api.settings;
  apiModule.api.settings = async () => ({});
  try {
    const user = userEvent.setup();
    render(
      <I18nextProvider i18n={i18n}><FeedbackHost />
        <MemoryRouter initialEntries={["/settings"]}>
          <Routes><Route path="*" element={<settingsPage.default />} /></Routes>
        </MemoryRouter>
      </I18nextProvider>,
    );
    const page = locale.settings.page as Record<string, any>;
    const tabs = page.tabs as Record<string, string>;
    const nav = screen.getByRole("navigation", { name: page.nav });
    // The first group has no label; the others are lists of their own, named by the group.
    assert.deepEqual(Object.keys(page.groups), ["sources", "system"]);
    for (const group of ["sources", "system"]) assert.ok(within(nav).getByRole("group", { name: page.groups[group] }));
    assert.deepEqual(within(within(nav).getByRole("group", { name: page.groups.sources })).getAllByRole("link").map((element) => element.textContent), [tabs.pull, tabs.sync]);
    assert.equal(within(nav).queryByRole("link", { name: tabs.marketplace }), null);
    assert.deepEqual(within(within(nav).getByRole("group", { name: page.groups.system })).getAllByRole("link").map((element) => element.textContent), [tabs.updates, tabs.data, tabs.diagnostics]);
    const link = (label: string) => within(nav).getAllByRole("link").find((element) => element.textContent === label)!;
    assert.deepEqual(within(nav).getAllByRole("link").map((element) => element.textContent),
      [tabs.general, tabs.access, tabs.inference, tabs["compute-containers"], tabs.integrations, tabs.pull, tabs.sync, tabs.updates, tabs.data, tabs.diagnostics]);
    assert.equal(link(tabs.general).getAttribute("aria-current"), "page");
    assert.ok(await screen.findByText(b.title));
    await waitFor(() => assert.equal(saveButton().disabled, false));
    await user.click(screen.getByRole("radio", { name: locale.colorMode.dark }));
    await user.click(screen.getByRole("radio", { name: b.themeColors.amber }));
    assert.equal(document.documentElement.dataset.theme, "dark");
    assert.equal(document.documentElement.dataset.themeColor, "amber");
    await user.click(link(tabs.pull));
    assert.equal(document.documentElement.dataset.theme, "light");
    assert.equal(document.documentElement.dataset.themeColor, undefined);
    await waitFor(() => assert.equal(link(tabs.pull).getAttribute("aria-current"), "page"));
    // A category with tabs opens on its first; the others are a click away.
    const pullTabs = within(screen.getByRole("tablist", { name: tabs.pull })).getAllByRole("tab");
    const pull = locale.settings.pull.tabs as Record<string, string>;
    assert.deepEqual(pullTabs.map((element, index) => element.textContent?.endsWith([pull.rules, pull.proxies, pull.credentials][index])), [true, true, true]);
    assert.equal(pullTabs[0].getAttribute("aria-selected"), "true");
    await user.click(pullTabs[2]);
    assert.ok(await screen.findByText(locale.settings.pull.credentials.intro));
    await user.click(link(tabs.inference));
    assert.ok(await screen.findByText(locale.settings.orphanCleanup.title), "orphan cleanup is an inference setting");
    link(tabs.integrations).focus();
    await user.keyboard("{Enter}");
    await waitFor(() => assert.equal(link(tabs.integrations).getAttribute("aria-current"), "page"));
    assert.ok(await screen.findByText(locale.settings.ai.service));
    assert.equal(screen.getByRole("heading", { level: 2 }).textContent, tabs.integrations, "one title per category");
  } finally {
    apiModule.api.settings = restoreSettings;
  }
});

test("Chinese appearance terms find the branding card", async () => {
  stub();
  const zh = await createI18n(["settings", "colorMode"], "zh");
  const user = userEvent.setup();
  render(<I18nextProvider i18n={zh.i18n}><FeedbackHost />
    <MemoryRouter initialEntries={["/settings"]}><settingsPage.default /></MemoryRouter>
  </I18nextProvider>);
  const box = screen.getByRole("combobox", { name: zh.locale.settings.page.search.label });
  for (const term of ["深色", "浅色", "暗色", "暗黑", "模式", "外观"]) {
    await user.type(box, term);
    assert.ok(await screen.findByRole("option", { name: new RegExp(zh.locale.settings.branding.title) }));
    await user.clear(box);
  }
});

test("the settings search finds a card by its title, a field or another word, and opens it", async () => {
  stub();
  const restoreSettings = apiModule.api.settings;
  apiModule.api.settings = async () => ({});
  try {
    const user = userEvent.setup();
    render(
      <I18nextProvider i18n={i18n}><FeedbackHost />
        <MemoryRouter initialEntries={["/settings"]}>
          <Routes><Route path="*" element={<settingsPage.default />} /><Route path="/where" element={null} /></Routes>
        </MemoryRouter>
      </I18nextProvider>,
    );
    const page = locale.settings.page as Record<string, any>;
    const box = screen.getByRole("combobox", { name: page.search.label });
    for (const term of [b.themeMode, "dark", "light", "mode", "appearance"]) {
      await user.type(box, term);
      assert.ok(await screen.findByRole("option", { name: new RegExp(b.title) }));
      await user.clear(box);
    }
    await user.type(box, "port");
    const option = await screen.findByRole("option", { name: new RegExp(locale.settings.listen.title) });
    assert.ok(option.textContent?.includes(page.tabs.access), "a result says where it is");
    await user.click(option);
    const nav = screen.getByRole("navigation", { name: page.nav });
    await waitFor(() => assert.equal(within(nav).getAllByRole("link").find((element) => element.textContent === page.tabs.access)?.getAttribute("aria-current"), "page"));
    assert.equal((screen.getByRole("combobox", { name: page.search.label }) as HTMLInputElement).value, "", "picking a result clears the search");
    await user.type(screen.getByRole("combobox", { name: page.search.label }), "zzzz-nothing");
    assert.ok(await screen.findByText(page.search.empty));
  } finally {
    apiModule.api.settings = restoreSettings;
  }
});

test("dropping a PNG on upload opens the crop dialog and keeps the draft", async () => {
  Object.assign(URL, { createObjectURL: () => "blob:test/dropped", revokeObjectURL: () => {} });
  stub();
  const user = userEvent.setup();
  render(<I18nextProvider i18n={i18n}><BrandingCard /></I18nextProvider>);
  await waitFor(() => assert.equal(saveButton().disabled, false));
  await user.type(screen.getByLabelText(b.productName), "Draft");
  const button = screen.getByRole("button", { name: b.uploadLogo });
  const dataTransfer = { types: ["Files"], files: [new File(["png"], "logo.png", { type: "image/png" })] };
  assert.equal(fireEvent.dragOver(button, { dataTransfer }), false);
  assert.equal(fireEvent.drop(button, { dataTransfer }), false);
  assert.ok(await screen.findByText(b.crop.title));
  await user.click(screen.getByRole("button", { name: locale.settings.common.cancel }));
  assert.equal((screen.getByLabelText(b.productName) as HTMLInputElement).value, "Draft");
});

test("a refused SVG names the logo it is about", async () => {
  const api = stub();
  const user = renderCard();
  await waitFor(() => assert.equal(productInput().disabled, false));
  await user.type(productInput(), "Acme");
  for (const [field, slot] of [["logo", "Light mode logo"], ["logo_dark", "Dark mode logo"]]) {
    api.failSaveWith(new APIError("BRANDING_SVG_UNSAFE", { field, found: "<iframe>" }, "refused", 400));
    await user.click(saveButton());
    assert.ok(await screen.findByText(new RegExp(`^Failed to save: ${slot}: This SVG file contains <iframe>`)));
    await waitFor(() => assert.equal(saveButton().disabled, false));
  }
});
