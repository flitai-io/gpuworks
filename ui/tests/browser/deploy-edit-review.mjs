import assert from 'node:assert/strict';
import { mkdtemp, rm, writeFile } from 'node:fs/promises';
import { basename, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { chromium } from 'playwright-core';
import { createServer } from 'vite';

const root = fileURLToPath(new URL('../../', import.meta.url));
const fixture = await mkdtemp(join(root, '.deploy-edit-review-'));
let server, browser;
try {
  await writeFile(join(fixture, 'index.html'), `<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">
<div id="root"></div><script type="module">
import { createElement as h } from 'react';
import { createRoot } from 'react-dom/client';
import { consoleLanguageReady } from '/src/i18n';
import Modal from '/src/pages/deploy/DeployEditConfirmModal';
import WeightSource from '/src/pages/deploy/DeployWeightSourceModal';
import '/src/app.css';
import '/src/pages/deploy/deployWizard.css';
import '/src/theme/layers.css';
import '/src/pages/deploy/deployEdit.css';
await consoleLanguageReady;
// deploymentChanges emits node_requirements as the JSON of a map of string lists.
const pools = Array.from({length: 40}, (_, i) => 'compute-pool-' + i);
const changes = [
  { field: 'node_requirements', layer: 'live',
    from: JSON.stringify({pool: pools}), to: JSON.stringify({pool: [...pools, 'x'.repeat(530)]}) },
  { field: 'quick_params.gpu_memory_utilization', layer: 'restart', from: '0.8', to: '0.9' },
];
const plan = { changes, restart: true, apply_options: ['none'], default_apply: 'none' };
const root = createRoot(document.getElementById('root'));
const source = {provider: 'huggingface', repo_id: 'Qwen/Qwen3-8B'};
const model = {id: 1, name: 'Qwen3-8B-' + 'x'.repeat(102), source: source.provider, source_id: source.repo_id,
  revision: '0123456789'.repeat(4), presence: {ready_nodes: 3, ready_storages: 2}};
window.showWeights = () => root.render(h(WeightSource, {open: true, matches: [model], useModel: 'template',
  selection: {spec: {weight_sources: [source]}}, choice: source}));
root.render(h(Modal, {review: {plan, body: {}}}));
</script>`);
  server = await createServer({ root, server: { host: '127.0.0.1', port: 0 } });
  await server.listen();
  browser = await chromium.launch({ channel: 'chrome', headless: true });
  const failures = [];
  const out = process.argv[2];
  for (const locale of ['zh', 'en']) {
    const page = await browser.newPage({ locale, reducedMotion: 'reduce' });
    await page.goto(server.resolvedUrls.local[0] + basename(fixture) + '/index.html');
    const capture = async (kind, width) => {
      if (!out) return;
      for (const theme of ['light', 'dark']) {
        await page.evaluate(mode => {
          document.documentElement.dataset.theme = mode;
          document.documentElement.className = mode;
        }, theme);
        await page.screenshot({ path: join(out, [kind, locale, width, theme].join('-') + '.png') });
      }
    };
    const dialog = page.getByRole('dialog');
    await dialog.getByText('node_requirements').waitFor();
    for (const width of [1440, 1280, 1024, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      const layout = await dialog.evaluate(element => {
        const cells = element.querySelector('tbody tr').cells;
        const field = document.createRange();
        field.selectNodeContents(cells[0].querySelector('code'));
        const setting = [...element.querySelectorAll('tbody code')].find(node => node.textContent === 'quick_params.gpu_memory_utilization');
        const textNodes = document.createTreeWalker(setting, NodeFilter.SHOW_TEXT);
        let splitSegment = false;
        while (textNodes.nextNode()) {
          const node = textNodes.currentNode;
          for (const match of node.textContent.matchAll(/[^.]+/g)) {
            const segment = document.createRange();
            segment.setStart(node, match.index);
            segment.setEnd(node, match.index + match[0].length);
            if (segment.getClientRects().length > 1) splitSegment = true;
          }
        }
        let outsideBadge = false;
        const heights = [];
        const labelLines = [...element.querySelectorAll('tbody .deploy-edit-layer')].map(label => {
          const range = document.createRange();
          range.selectNodeContents(label.querySelector('[data-slot=badge-label]'));
          const box = label.getBoundingClientRect();
          heights.push(box.height);
          for (const line of range.getClientRects()) {
            if (line.top < box.top - 1 || line.bottom > box.bottom + 1 ||
                line.left < box.left - 1 || line.right > box.right + 1) outsideBadge = true;
          }
          return range.getClientRects().length;
        });
        const containers = element.querySelectorAll('[data-slot=dialog-content], [data-slot=table-container], td, pre, [data-slot=badge]');
        return {
          width: element.clientWidth,
          fieldLines: field.getClientRects().length,
          fieldName: setting.textContent,
          splitSegment,
          labelLines, outsideBadge, heights,
          valueWidths: [cells[1].clientWidth, cells[2].clientWidth],
          overflow: [...containers].some(node => node.scrollWidth > node.clientWidth + 1),
        };
      });
      const context = locale + ' at ' + width + 'px';
      if (out) console.log(context, 'review', layout.labelLines, layout.outsideBadge, layout.heights);
      layout.labelLines.forEach((lines, index) => {
        const expected = lines === 1 ? 20 : lines * 16 + 4;
        if (layout.heights[index] !== expected) failures.push(['badge height', context, layout.heights[index], expected]);
      });
      if (layout.outsideBadge) failures.push('text outside effect badge: ' + context);
      await capture('review', width);
      assert.equal(layout.overflow, false, 'horizontal overflow: ' + context);
      assert.ok(Math.abs(layout.valueWidths[0] - layout.valueWidths[1]) <= 1, 'unequal value columns: ' + context);
      if (width >= 1024) {
        assert.ok(layout.width > 900, 'dialog too narrow: ' + context);
        assert.equal(layout.fieldLines, 1, 'wrapped field: ' + context);
        assert.equal(layout.fieldName, 'quick_params.gpu_memory_utilization', 'field text: ' + context);
        assert.equal(layout.splitSegment, false, 'split field path segment: ' + context);
        assert.deepEqual(layout.labelLines, [1, 1], 'wrapped effect label: ' + context);
      }
    }
    await page.evaluate(() => window.showWeights());
    await dialog.getByText('Qwen/Qwen3-8B', {exact: true}).waitFor();
    for (const width of [390, 1024, 1280, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      const row = dialog.locator('label').first();
      const bounds = await row.evaluate(label => {
        const body = label.closest('[role=radiogroup]').parentElement;
        const box = body.getBoundingClientRect();
        const range = document.createRange();
        range.selectNodeContents(label);
        const clipped = [...range.getClientRects()].some(line =>
          line.width > 0 && (line.left < box.left - 1 || line.right > box.right + 1));
        return { width: body.clientWidth, scroll: body.scrollWidth, clipped };
      });
      if (out) console.log(locale, width, 'weight source', bounds);
      if (bounds.clipped || bounds.scroll > bounds.width + 1) failures.push(['weight source', locale, width, bounds]);
      await capture('weights', width);
      await dialog.getByRole('combobox').click();
      const option = page.getByRole('option', {name: /Qwen\/Qwen3-8B/});
      const rect = await option.boundingBox();
      if (!rect || rect.x < 0 || rect.x + rect.width > width) failures.push(['source option', locale, width, rect]);
      await page.keyboard.press('Escape');
    }
    await page.close();
  }
  assert.deepEqual(failures, []);
  console.log('Deployment review and weight sources fit both locales at all tested widths.');
} finally {
  await browser?.close();
  await server?.close();
  await rm(fixture, { recursive: true, force: true });
}
