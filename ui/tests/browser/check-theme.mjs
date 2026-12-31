// The previous UI only honours dark mode with the preview flag enabled.
export function setCheckPreferences({ locale, theme, baseline }) {
  localStorage.setItem("i18nextLng", locale);
  localStorage.setItem("gpuworks.navCollapsed", "0");
  localStorage.setItem("gpuworks.theme", theme);
  if (baseline && theme === "dark") localStorage.setItem("gpuworks.themePreview", "1");
}

export async function themeScreenshot(page, theme, path) {
  const actual = await page.evaluate(() => document.documentElement.dataset.theme);
  if (actual !== theme) throw new Error(`${path}: expected ${theme}, saw ${actual}`);
  await page.screenshot({ path });
}
