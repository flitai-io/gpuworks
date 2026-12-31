// Real Chromium regression check of shared CSS and production chart/terminal
// options. Uses synthetic data; does not claim server or SSH integration coverage.
// node tests/browser/semantic-visuals.mjs /absolute/output/directory
import { setCheckPreferences, themeScreenshot } from './check-theme.mjs';
import { textContrast } from './text-contrast.mjs';
import { checkTrack } from './track-contrast.mjs';
import { checkEditorChart } from './editor-chart-contrast.mjs';
import assert from 'node:assert/strict';
import { mkdir, writeFile, unlink } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { resolve } from 'node:path';
import { createServer } from 'vite';
import { chromium } from 'playwright-core';
const root = fileURLToPath(new URL('../../', import.meta.url));
const out = resolve(process.argv[2] ?? 'semantic-visuals-report');
await mkdir(out, { recursive: true });
const fixture = resolve(root, '.__semantic-check.html');
const html = `<!doctype html><html><head><meta charset="utf-8"><script>
const p = new URLSearchParams(location.search);document.documentElement.dataset.theme=p.get('theme');
document.documentElement.classList.toggle('dark',p.get('theme')==='dark');
</script></head><body><main style="padding:24px;max-width:100%;font-size:16px">
<h1 style="font-size:18px">GPUWorks</h1><p id="body" style="font-size:var(--font-size-body)"></p>
<div id="bubble" style="background:#1f5fd6;color:#fff;padding:6px 10px">why slow? / 为什么慢？</div>
<pre id="log"><span id="event">[system] Replica started / 副本已启动</span>\nINFO ready / 服务已就绪</pre>
<pre class="code-block text-label">curl http://localhost:8080/v1/models</pre>
<div><pre class="code-block">kubectl get pods</pre></div>
<div class="deploy-command-preview"><pre>docker run gpuworks</pre></div>
<div class="deploy-runtime-command"><pre>python -m vllm.entrypoints.openai.api_server</pre></div>
<div class="markdown-content"><pre><code>echo GPUWorks</code></pre></div>
<pre class="playground-preview-source">console.log('GPUWorks')</pre>
<pre class="playground-realtime-log">[INFO] connected</pre>
<pre class="template-command-preview">export MODEL_PATH=/models</pre>
<div class="template-operation-usage"><pre>curl localhost:8080/health</pre></div>
<div class="batch-api-step"><pre class="code-block">curl http://localhost:8080/v1/batches</pre></div>
<pre style="background:#111827;color:#f9fafb">GPU health: OK</pre>
<div class="node-terminal" style="height:160px"><div class="node-terminal-bar"><span>Host · gpu-node-1</span></div><div id="terminal" class="node-terminal-surface"></div></div></main>
<script type="module">
import '/tests/browser/editor-chart-fixture.mjs';
import '/tests/browser/track-contrast.mjs';
import {createElement} from 'react';
import {createRoot} from 'react-dom/client';
import {flushSync} from 'react-dom';
import {NumberInput} from '/src/ui-kit/NumberInput.tsx';
import SettingsSearch from '/src/pages/settings/SettingsSearchBox.tsx';
import LogoCropModal from '/src/pages/settings/LogoCropModal.tsx';
window.mountCrop = mode => {
  const host = document.createElement('section');
  document.body.append(host);
  const root = createRoot(host);
  const file = new File(['<svg xmlns="http://www.w3.org/2000/svg" width="100" height="24"/>'], 'logo.svg', {type:'image/svg+xml'});
  flushSync(() => root.render(createElement(LogoCropModal, {mode, file, onCancel:()=>{}, onConfirm:()=>{}})));
  return () => { root.unmount(); host.remove(); };
};
import {Button} from '/src/components/ui/button.tsx';
import {Calendar} from '/src/components/ui/calendar.tsx';
window.mountControls = () => {
  const host = document.createElement('section');
  document.body.append(host);
  const root = createRoot(host);
  host.id = 'contrast-controls';
  const from = new Date(2026, 1, 10);
  flushSync(() => root.render(createElement('div', null,
    createElement(Button, {id:'contrast-button'}, 'Save'),
    createElement(Calendar, { mode:'range', month:from, selected:{from, to:new Date(2026, 1, 14)} }),
    createElement(NumberInput, { disabled:true, value:3, unit:'GiB' }),
    createElement(SettingsSearch, { items:[], onPick:()=>{} })
  )));
  return () => { root.unmount(); host.remove(); };
};
import '/src/app.css';import '/src/theme/palette.generated.css';import '/src/theme/layers.css';
import '/src/pages/playground/playground.css';import '/src/pages/deploy/deployRuntimePreview.css';
import '/src/pages/inferenceTemplateFlat.css';import '/node_modules/@xterm/xterm/css/xterm.css';
import '/src/pages/batches/batches.css';
import {Terminal} from '@xterm/xterm';
import {terminalOptions,logSurfaceStyle,logEventStyle,logSelection,provideFixedDarkSelection,onBrandSelection,onBrandSelectionStyle} from '/src/theme/terminalTheme.ts';
provideFixedDarkSelection(document.documentElement);
const zh=new URLSearchParams(location.search).get('locale')==='zh';
document.getElementById('body').textContent=zh?'正文 14px；命令、终端 14px':'Body 14px; commands and terminal 14px';
document.querySelector('.node-terminal').style.background=terminalOptions.theme.background;
for(const [k,v] of Object.entries(logSurfaceStyle)) document.querySelector('#log').style.setProperty(k.startsWith('--')?k:k.replace(/[A-Z]/g,c=>'-'+c.toLowerCase()),v);
Object.assign(document.querySelector('#event').style,logEventStyle);
for(const [k,v] of Object.entries(onBrandSelectionStyle)) document.querySelector('#bubble').style.setProperty(k,v);
const terminal=new Terminal({...terminalOptions,rows:5,cols:60});terminal.open(document.getElementById('terminal'));
terminal.write('\\x1b[35mMagenta / 紫色\\x1b[0m  normal\\r\\n\\x1b[31mRed\\x1b[32m Green\\x1b[33m Yellow\\x1b[34m Blue\\x1b[36m Cyan\\x1b[0m');
window.result={logSelection,onBrandSelection,expectedBackground:terminal.options.theme.background,font:terminal.options.fontSize,contrast:terminal.options.minimumContrastRatio};
</script></body></html>`;
let server, browser;
try {
  await writeFile(fixture, html);
  server = await createServer({ root, server: { host: '127.0.0.1', port: 0 } });
  await server.listen();
  browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' });
  const baseline = await browser.newPage();
  await baseline.addInitScript(setCheckPreferences, { locale: 'en', theme: 'dark', baseline: true });
  await baseline.goto(server.resolvedUrls.local[0] + '.__semantic-check.html?theme=light');
  await baseline.evaluate(() => {
    document.documentElement.dataset.theme = localStorage.getItem('gpuworks.themePreview') === '1'
      ? localStorage.getItem('gpuworks.theme') : 'light';
  });
  await assert.rejects(themeScreenshot(baseline, 'light', resolve(out, 'mismatch.png')), /expected light, saw dark/);
  await baseline.close();
  const results = [];
  for (const theme of ['light', 'dark']) for (const locale of ['zh', 'en']) for (const width of [1440, 768]) {
    const page = await browser.newPage({ viewport: { width, height: 1400 } });
    const errors = []; page.on('pageerror', (e) => errors.push(e.message));
    await page.goto(`${server.resolvedUrls.local[0]}.__semantic-check.html?theme=${theme}&locale=${locale}`);
    await page.waitForFunction(() => window.result, null, { timeout: 30000 }).catch((error) => { throw new Error(errors.join('\n') || error.message); });
    for (const mode of ['light', 'dark']) {
      await page.evaluate(mode => { window.closeCrop = window.mountCrop(mode); }, mode);
      const stage = await page.locator('.logo-crop-stage').evaluate(el => {
        const s = getComputedStyle(el);
        return [s.backgroundColor, s.backgroundImage, s.backgroundSize];
      });
      assert.equal(stage[0], mode === 'light' ? 'rgb(245, 247, 250)' : 'rgb(23, 26, 31)');
      assert.match(stage[1], /repeating-conic-gradient/);
      assert.equal(stage[2], '16px 16px');
      assert.equal(await page.locator('.logo-crop-preview').evaluate(el => getComputedStyle(el).backgroundColor), stage[0]);
      await page.evaluate(() => window.closeCrop());
    }
    await checkTrack(page);
    if (theme === 'dark') {
      await page.evaluate(() => {
        window.removeControls = window.mountControls();
      });
      assert.equal(await page.locator('[data-range-middle=true]').count(), 3);
      assert.equal(await page.locator('#contrast-controls input:placeholder-shown').count(), 1);
      assert.equal(await page.locator('#contrast-controls [data-slot=input-group-addon]').filter({hasText:'GiB'}).count(), 1);
      const controls = await textContrast(page, '#contrast-controls');
      assert.ok(controls.checked >= 30);
      assert.deepEqual(controls.findings, []);
      await page.locator('#contrast-button').evaluate(button => {
        button.style.color = 'white';
        button.querySelector('[data-slot=button-background]').style.cssText = 'transition:none;background:white';
      });
      const broken = await textContrast(page, '#contrast-button');
      assert.match(broken.findings[0].detail, /255,255,255 = 1.000/);
      await page.evaluate(() => window.removeControls());
      await page.evaluate(() => {
        const box = document.createElement('div');
        box.id = 'contrast-probe';
        box.style.cssText = 'position:fixed;top:0;left:0;z-index:9999;color:white';
        box.innerHTML = '<div style="background:linear-gradient(white,#eee)">Unreadable</div>' +
          '<div style="background:linear-gradient(black,#222)">Readable</div>' +
          '<div style="background-image:url(data:image/svg+xml,%3Csvg/%3E)">Unknown</div>' + '<div style="background:white;color:white">Invisible</div>' +
          '<input style="background:white;color:white" value="Invisible"><button disabled style="background:white;color:white">Inactive</button>';
        document.body.append(box);
      });
      const probe = await textContrast(page, '#contrast-probe');
      assert.equal(probe.findings.filter(f => f.detail.includes('on gradient')).length, 1);
      assert.ok(probe.findings.some(f => f.detail.includes('needs a rendered fixture')));
      assert.equal(probe.findings.length, 4, JSON.stringify(probe.findings));
      await page.locator('#contrast-probe').evaluate(el => el.remove());
      await checkEditorChart(page);
    }
    await page.emulateMedia({ contrast: 'more' });
    const borders = await page.evaluate(() => {
      const probe = document.createElement('input');
      document.body.append(probe);
      const luminance = (token) => {
        probe.style.color = 'var(--' + token + ')';
        const rgb = getComputedStyle(probe).color.match(/\d+/g).map(v => Number(v) / 255);
        return rgb.map(v => v <= .04045 ? v / 12.92 : ((v + .055) / 1.055) ** 2.4)
          .reduce((sum, v, i) => sum + v * [.2126, .7152, .0722][i], 0);
      };
      const ratios = ['input', 'input-hover'].flatMap(edge =>
        ['surface-floating', 'surface-overlay', 'surface-base', 'surface-raised'].map(surface => {
          const a = luminance(edge), b = luminance(surface);
          return (Math.max(a, b) + .05) / (Math.min(a, b) + .05);
        }));
      probe.remove();
      return ratios;
    });
    assert.ok(Math.min(...borders) >= 3, theme + ' high contrast borders ' + borders);
    await page.emulateMedia({ contrast: 'no-preference' });
    const generating = await page.evaluate(() => {
      document.documentElement.dataset.themeColor = 'cinnabar';
      const sample = document.createElement('div');
      sample.innerHTML = '<span class="playground-conversation-busy"></span><span class="playground-conversations-badge">2</span>';
      sample.style.cssText = 'color:var(--fg-info);background:var(--info-surface)';
      document.body.append(sample);
      const [busy, badge] = [...sample.children].map(el => getComputedStyle(el));
      const info = getComputedStyle(sample);
      const result = { busy: busy.color, badge: badge.color, surface: badge.backgroundColor,
        foreground: info.color, background: info.backgroundColor };
      sample.remove();
      delete document.documentElement.dataset.themeColor;
      return result;
    });
    assert.equal(generating.busy, generating.foreground, 'reply in progress uses the information colour');
    assert.equal(generating.badge, generating.foreground, 'the collapsed count uses the same colour');
    assert.equal(generating.surface, generating.background);
    const rows = await page.evaluate(() => {
      const table = document.createElement('table');
      table.innerHTML = '<tbody><tr data-state="selected"><td class="resource-table-cell">A</td>' +
        '<td class="resource-table-cell resource-table-pinned" style="background-color:var(--surface-floating)">B</td></tr></tbody>';
      document.body.append(table);
      const layers = () => [...table.querySelectorAll('td')].map(cell => getComputedStyle(cell).backgroundImage);
      const standard = layers();
      document.documentElement.dataset.themeColor = 'cinnabar';
      const cinnabar = layers();
      const sample = document.createElement('div');
      const strength = document.documentElement.classList.contains('dark') ? 22 : 80;
      const tint = `color-mix(in srgb, var(--brand-soft) ${strength}%, transparent)`;
      sample.style.backgroundImage = `linear-gradient(${tint}, ${tint})`;
      document.body.append(sample);
      const expectedTint = getComputedStyle(sample).backgroundImage;
      sample.remove();
      document.documentElement.dataset.themeColor = 'amber';
      const amber = layers();
      const control = document.createElement('div');
      control.dataset.slot = 'switch-control';
      control.innerHTML = '<span data-slot="switch-thumb" class="bg-fg-on-primary-action"></span>';
      document.body.append(control);
      const thumb = () => getComputedStyle(control.firstChild).backgroundColor;
      const off = thumb();
      control.setAttribute('aria-checked', 'true');
      const on = thumb();
      control.style.color = 'var(--fg-on-brand)';
      const expected = getComputedStyle(control).color;
      control.remove();
      table.rows[0].removeAttribute('data-state');
      const cleared = layers();
      delete document.documentElement.dataset.themeColor;
      table.remove();
      return { standard, amber, cinnabar, expectedTint, cleared, off, on, expected };
    });
    assert.equal(rows.on, rows.expected, 'a checked switch uses the foreground of its brand track');
    if (theme === 'dark') assert.notEqual(rows.on, rows.off);
    for (const layers of [rows.standard, rows.amber, rows.cinnabar]) {
      assert.notEqual(layers[0], 'none');
      assert.equal(layers[0], layers[1], 'pinned and ordinary cells share the selection tint');
    }
    assert.equal(rows.cinnabar[0], rows.expectedTint, 'dark selection uses a subtler tint, light selection stays unchanged');
    assert.notEqual(rows.standard[0], rows.amber[0], 'the selected row follows the platform colour');
    assert.deepEqual(rows.cleared, ['none', 'none']);
    const defaults = await page.evaluate(() => {
      const sample = document.createElement('div');
      sample.innerHTML = '<h2>Heading</h2><a href="#body">Link</a><span style="color:var(--fg-brand)"></span><div data-slot="table-container"></div>';
      document.body.append(sample);
      const body = getComputedStyle(document.body);
      const values = {
        font: body.fontFamily, size: body.fontSize, line: body.lineHeight,
        box: getComputedStyle(sample).boxSizing, pseudo: getComputedStyle(sample, '::before').boxSizing,
        heading: getComputedStyle(sample.querySelector('h2')).margin,
        link: getComputedStyle(sample.querySelector('a')).color === getComputedStyle(sample.querySelector('span')).color,
        scrollbar: getComputedStyle(sample.lastElementChild, '::-webkit-scrollbar').height,
      };
      sample.remove();
      return values;
    });
    assert.match(defaults.font, /Inter/);
    assert.equal(defaults.size, '14px');
    assert.equal(defaults.line, '20px');
    assert.equal(defaults.box, 'border-box');
    assert.equal(defaults.pseudo, 'border-box');
    assert.equal(defaults.heading, '0px');
    assert.equal(defaults.link, true);
    assert.equal(defaults.scrollbar, '8px');
    const result = await page.evaluate(() => ({...window.result,
      eventColor: getComputedStyle(document.querySelector('#event')).color,
      bodyFont: getComputedStyle(document.querySelector('#body')).fontSize,
      code: [...document.querySelectorAll('pre, pre code')].map(el => ({class:el.className,font:getComputedStyle(el).fontSize, family:getComputedStyle(el).fontFamily})),
      terminalBackground: getComputedStyle(document.querySelector('.node-terminal')).backgroundColor,
      xtermBackground: getComputedStyle(document.querySelector('.xterm-viewport')).backgroundColor,
      overflow: document.documentElement.scrollWidth > innerWidth,
      // The log surface is dark in both themes, so its selection must be the
      // dark tint there while the page around it keeps the theme's own.
      selection: { log: getComputedStyle(document.querySelector('#log'), '::selection').backgroundColor,
        logToken: getComputedStyle(document.querySelector('#log')).getPropertyValue('--text-selection').trim(),
        body: getComputedStyle(document.querySelector('#body'), '::selection').backgroundColor,
        // Stylesheet surfaces with a literal dark background (theme/layers.css).
        surfaces: Object.fromEntries(['.code-block', '.deploy-command-preview', '.deploy-runtime-command pre', '.markdown-content pre code',
          '.playground-preview-source', '.playground-realtime-log', '.template-command-preview', '.template-operation-usage pre', '.node-terminal-bar']
          .map((selector) => [selector, getComputedStyle(document.querySelector(selector), '::selection').backgroundColor])),
        bubble: getComputedStyle(document.querySelector('#bubble'), '::selection').backgroundColor },
    }));
    assert.deepEqual(errors, []); assert.equal(result.bodyFont, '14px'); assert.equal(result.eventColor, 'rgb(161, 210, 254)');
    for (const code of result.code) { assert.equal(code.font, '14px', code.class); assert.match(code.family, /monospace/); }
    const expectedBackground = `rgb(${result.expectedBackground.slice(1).match(/../g).map(v => parseInt(v,16)).join(', ')})`;
    assert.equal(result.terminalBackground, expectedBackground);
    assert.equal(result.xtermBackground, 'rgba(0, 0, 0, 0)', 'transparent viewport inherits the same terminal surface');
    assert.equal(result.selection.logToken, result.logSelection);
    // The assistant's question bubble (brand blue in both themes) selects with the on-brand tint.
    assert.equal(result.selection.bubble, 'color(srgb 0 0.0156863 0.0509804 / 0.35)', `${theme}: on-brand tint ${result.onBrandSelection}`);
    if (theme === 'light') assert.notEqual(result.selection.log, result.selection.body, 'the light page tint is not used on the dark log');
    assert.equal(result.font, 14); assert.equal(result.contrast, 4.5); assert.equal(result.overflow, false);
    await page.screenshot({ path: resolve(out, `${theme}-${locale}-${width}.png`), fullPage:true });
    results.push({theme,locale,width,...result}); await page.close();
  }
  const darkTint = results.find((r) => r.theme === 'dark').selection.body;
  for (const r of results) assert.equal(r.selection.log, darkTint, `${r.theme}/${r.locale}/${r.width}: the log selects with the dark theme's tint`);
  for (const r of results) for (const [selector, colour] of Object.entries(r.selection.surfaces)) {
    assert.equal(colour, darkTint, `${r.theme}/${r.locale}/${r.width}: ${selector} selects with the dark theme's tint`);
  }
  await writeFile(resolve(out, 'results.json'), JSON.stringify(results,null,2));
  console.log(`Passed ${results.length} theme/locale/width combinations; ${out}`);
} finally {
  await browser?.close(); await server?.close(); await unlink(fixture);
}
