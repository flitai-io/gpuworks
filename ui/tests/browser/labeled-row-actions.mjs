// Layout check of a group header's labelled actions (RowActions `labeled`, as
// the E-HPC cluster group header carries them; a table row keeps icon buttons), with
// synthetic data: each button is one horizontal row, its icon left of its name,
// as tall as a small control, and its text is not cut. Not a live server test.
// The same themes and widths cover switch alignment and contrast, disabled
// checkbox labels and the two kinds of select trigger.
// Usage: node tests/browser/labeled-row-actions.mjs /absolute/output/path
import assert from 'node:assert/strict';
import { mkdir, writeFile, unlink } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { resolve } from 'node:path';
import { createServer } from 'vite';
import { chromium } from 'playwright-core';
const root = fileURLToPath(new URL('../../', import.meta.url));
const out = resolve(process.argv[2] ?? '/tmp/gpuworks-labeled-row-actions');
await mkdir(out, { recursive: true });
const fixture = resolve(root, '.__labeled-row-actions.html');
const html = `<!doctype html><html><head><meta charset="utf-8"><script>
const p=new URLSearchParams(location.search);document.documentElement.dataset.theme=p.get('theme');document.documentElement.classList.toggle('dark',p.get('theme')==='dark');
</script></head><body><div id="root"></div><script type="module">
import '/src/app.css';import '/src/theme/layers.css';
import React from 'react';import {createRoot} from 'react-dom/client';import {MemoryRouter} from 'react-router-dom';
import {createInstance} from 'i18next';import {I18nextProvider,initReactI18next} from 'react-i18next';
import {TableGroup} from '/src/pages/platforms/GroupRows.tsx';import SlurmEntryActions from '/src/pages/slurm/SlurmEntryActions.tsx';import SlurmEntryStatus from '/src/pages/slurm/SlurmEntryStatus.tsx';
import {Switch} from '/src/ui-kit/Switch';
import {OptionSelect} from '/src/ui-kit/OptionSelect';
import {Checkbox} from '/src/components/ui/checkbox';
import {Combobox, ComboboxInput} from '/src/components/ui/combobox';
import {Table} from '/src/components/ui/table';
const bundles=import.meta.glob('/src/i18n/locales/*/*.json',{eager:true,import:'default'});const resources={};for(const [path,data] of Object.entries(bundles)){const parts=path.split('/');(resources[parts.at(-2)]??={})[parts.at(-1).replace('.json','')]=data;}
const locale=new URLSearchParams(location.search).get('locale');const i18n=createInstance();await i18n.use(initReactI18next).init({lng:locale,resources,defaultNS:'common',interpolation:{escapeValue:false}});
const e=React.createElement;
const entry={id:7,uuid:'s-7',name:'slurm25.05.5-cluster-20261118',server_url:'https://gpuworks.example',state:'pending',stalled:false,revoked:false,can_apply:true,can_remove:true,node_count:0,slurm_gpu_nodes:0,setup_command:'curl x | sh',source:{provider_id:3,provider_name:'ali-prod',provider_kind:'aliyun',provider_cluster_id:'ehpc-sz-1'}};
const group=(state)=>e(TableGroup,{name:'gpu-lab',colSpan:4,open:false,onToggle:()=>{},title:e('strong',null,'gpu-lab'),extra:e(React.Fragment,null,e(SlurmEntryStatus,{cluster:{...entry,state}}),e(SlurmEntryActions,{cluster:{...entry,state},onChanged:()=>{},labeled:true}))});
createRoot(document.getElementById('root')).render(e(I18nextProvider,{i18n},e(MemoryRouter,null,e(Table,null,group('pending'),group('active')))));
// Render the disabled controls after measuring the group actions. Input
// groups also use role=group, and are independent of the table.
window.showControls=()=>{
  const row=document.createElement('div');
  row.id='controls';
  row.style.background='var(--surface-floating)';
  document.body.appendChild(row);
  createRoot(row).render(e(I18nextProvider, {i18n},
    e(Switch, {label: i18n.t('healthCheck.title'), checked: false}),
    e('label', {className: 'inline-flex items-center gap-2 text-fg-default'},
      e(Checkbox, {disabled: true}), i18n.t('healthCheck.enable')),
    e('em', {className: 'text-fg-subtle'}),
    e(OptionSelect, {disabled: true, options: [], onChange: () => {}}),
    e(Combobox, {disabled: true}, e(ComboboxInput, {disabled: true, triggerAriaLabel: i18n.t('picker.open')}))));
};
window.ready=true;
</script></body></html>`;
let server, browser;
try {
  await writeFile(fixture, html);
  server = await createServer({ root, server: { host: '127.0.0.1', port: 0 } }); await server.listen();
  browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH, headless: true } : { channel: 'chrome', headless: true });
  for (const theme of ['light', 'dark']) for (const locale of ['zh', 'en']) for (const width of [1440, 1024]) {
    const page = await browser.newPage({ viewport: { width, height: 500 } });
    await page.goto(server.resolvedUrls.local[0] + '.__labeled-row-actions.html?theme=' + theme + '&locale=' + locale);
    await page.waitForFunction(() => window.ready && document.querySelectorAll('[role=group] button').length >= 6);
    const buttons = await page.evaluate(() => [...document.querySelectorAll('[role=group] button')].map((button) => {
      const box = button.getBoundingClientRect(), icon = button.querySelector('svg')?.getBoundingClientRect(), label = button.querySelector('[data-slot=button-label]'), text = label?.getBoundingClientRect();
      return { name: button.textContent, height: box.height, iconLeftOfText: !!icon && !!text && icon.right <= text.left + 1 && Math.abs((icon.top + icon.bottom) / 2 - (text.top + text.bottom) / 2) < 6,
        textFits: !!label && label.scrollWidth <= label.clientWidth + 1 && text.left >= box.left && text.right <= box.right + 1 && text.top >= box.top - 1 && text.bottom <= box.bottom + 1, small: box.height <= 36 };
    }));
    const where = JSON.stringify({ theme, locale, width });
    assert.ok(buttons.length >= 6, 'both headers carry their buttons: ' + where);
    for (const button of buttons) {
      assert.ok(button.iconLeftOfText, 'icon left of the name, on one line: ' + JSON.stringify(button) + where);
      assert.ok(button.textFits, 'the name is not clipped: ' + JSON.stringify(button) + where);
      assert.ok(button.small, 'as tall as a small control: ' + JSON.stringify(button) + where);
    }
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    assert.ok(overflow <= 1, 'no horizontal page scroll: ' + where);
    await page.screenshot({ path: resolve(out, `labeled-${theme}-${locale}-${width}.png`) });
    await page.evaluate(() => window.showControls());
    await page.locator('#controls [role=switch]').waitFor();
    const controls = await page.evaluate(() => {
      const row = document.querySelector('#controls');
      const track = row.querySelector('[role=switch]');
      // Composite translucent tokens over the actual card before measuring.
      const ctx = document.createElement('canvas').getContext('2d');
      function luminance(color) {
        ctx.fillStyle = color;
        ctx.fillRect(0, 0, 1, 1);
        const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data;
        const linear = [r, g, b].map(c => c <= 10 ? c / 3294.6 : ((c / 255 + .055) / 1.055) ** 2.4);
        return .2126 * linear[0] + .7152 * linear[1] + .0722 * linear[2];
      }
      const surface = getComputedStyle(row).backgroundColor;
      const bg = luminance(surface), off = luminance(getComputedStyle(track).backgroundColor);
      const fill = selector => getComputedStyle(row.querySelector(selector)).backgroundColor;
      return {
        contrast: (Math.max(bg, off) + .05) / (Math.min(bg, off) + .05),
        inset: track.getBoundingClientRect().left - row.getBoundingClientRect().left,
        label: getComputedStyle(row.querySelector('label')).color,
        muted: getComputedStyle(row.querySelector('em')).color,
        select: fill('[data-slot=select-trigger]'),
        search: fill('[data-slot=combobox-input]'),
        surface,
      };
    });
    assert.ok(controls.contrast >= 3, theme + ' off switch contrast ' + controls.contrast);
    assert.equal(controls.inset, 0);
    assert.equal(controls.label, controls.muted);
    for (const fill of [controls.select, controls.search]) {
      assert.notEqual(fill, controls.surface);
      assert.notEqual(fill, 'rgba(0, 0, 0, 0)');
    }
    console.log(where, 'off switch contrast', controls.contrast);
    await page.locator('#controls').screenshot({ path: resolve(out, `controls-${theme}-${locale}-${width}.png`) });
    await page.close();
  }
  console.log('labelled row actions: ok');
} finally { await browser?.close(); await server?.close(); await unlink(fixture).catch(() => {}); }
