import assert from 'node:assert/strict';

function luminance(css) {
  const rgb = css.match(/^rgb\((\d+), (\d+), (\d+)\)$/);
  assert.ok(rgb, 'Expected opaque editor and chart colours, got ' + css);
  return rgb.slice(1).map(n => Number(n) / 255)
    .map(n => n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4)
    .reduce((sum, n, i) => sum + n * [0.2126, 0.7152, 0.0722][i], 0);
}

async function sampleEditor(page, id) {
  const editor = page.locator('#' + id);
  const selectors = ['.cm-textfield', '.cm-button'];
  if (id === 'yaml-edit') {
    await editor.locator('.cm-foldGutter span[title="Fold line"]:visible').first().click();
    await editor.locator('.cm-foldPlaceholder').waitFor();
    selectors.push('.cm-foldPlaceholder');
  }
  await editor.locator('.cm-content').press('ControlOrMeta+f');
  await editor.locator('.cm-search input[name=search]:focus').waitFor();
  return editor.evaluate((root, selectors) => {
    const samples = [];
    const surface = getComputedStyle(root.closest('section')).backgroundColor;
    for (const selector of selectors) {
      const elements = root.querySelectorAll(selector);
      if (!elements.length) throw Error(root.id + ' missing ' + selector);
      for (const element of elements) {
        const style = getComputedStyle(element);
        // The unthemed light panel can have good contrast against itself.
        if (selector === '.cm-textfield' && style.backgroundColor !== surface) {
          throw Error(root.id + ' search field does not use the floating surface');
        }
        // CodeMirror's default buttons paint an opaque gradient over the fill.
        const backgrounds = style.backgroundImage === 'none' ? [style.backgroundColor]
          : style.backgroundImage.match(/rgb\([^)]+\)/g);
        if (!backgrounds?.length) throw Error(selector + ' has an unmeasured background image');
        for (const bg of backgrounds) samples.push([root.id + ' ' + selector, style.color, bg]);
      }
    }
    return samples;
  }, selectors);
}

export async function checkEditorChart(page) {
  const samples = await page.evaluate(async () => {
    const { sampleChart } = await import('/tests/browser/editor-chart-fixture.mjs');
    return sampleChart(document.documentElement.dataset.theme, new URLSearchParams(location.search).get('locale'));
  });
  const unmount = await page.evaluateHandle(async () => {
    const { mountEditors } = await import('/tests/browser/editor-chart-fixture.mjs');
    return mountEditors();
  });
  try {
    for (const id of ['yaml-edit', 'yaml-view']) samples.push(...await sampleEditor(page, id));
  } finally {
    await unmount.evaluate(cleanup => cleanup());
    await unmount.dispose();
  }
  for (const [name, foreground, background] of samples) {
    const a = luminance(foreground), b = luminance(background);
    const ratio = (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
    assert.ok(ratio >= 4.5, name + ' contrast ' + ratio + ' on ' + background);
  }
}
