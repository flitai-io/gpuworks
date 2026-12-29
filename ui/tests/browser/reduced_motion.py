#!/usr/bin/env python3
"""Browser component regression for popup geometry under reduced motion.

Run `make test-ui-motion` with UI dependencies, Python Playwright and its
Chromium installed. Uses the real Zeron components and application CSS;
no server, network fixtures or GPU are involved. This checks shared layout,
not the management API or a complete product workflow.
"""

import os
import re
import subprocess
import unittest
from pathlib import Path

from playwright.sync_api import expect, sync_playwright


UI = Path(__file__).resolve().parents[2]
FIXTURE = """
const React = require('react');
const {createRoot} = require('react-dom/client');
const {Button} = require('./src/components/ui/button');
const {OptionSelect} = require('./src/ui-kit/OptionSelect');
const {DropdownMenu, DropdownTrigger, DropdownContent} = require('./src/components/ui/dropdown');
const {MenuItem} = require('./src/components/ui/menu-item');
const {Dialog, DialogContent, DialogTitle} = require('./src/components/ui/dialog');
const {Popover, PopoverTrigger, PopoverContent} = require('./src/components/ui/popover');
const {Tooltip} = require('./src/components/ui/tooltip');
const {Calendar} = require('./src/components/ui/calendar');
const h = React.createElement;
const LONG_TOOLTIP_DETAIL = [
  'Recovery blocked',
  'The node rejected the SSH credential.',
  "unreachable: ssh handshake failed (tried: platform key SHA256:CgS1MGKwAUOux83pNhKeYC7XU1LHovPJG2G9dqw4VJk); run on it: echo 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIMamoz2DLMuDFXzTgahKDIMTfH8C74XqZOb/YPkHfMUm gpuworks@host' >> ~/.ssh/authorized_keys",
].join('\\n');
function App() {
  const [value, setValue] = React.useState('none');
  const [open, setOpen] = React.useState(false);
  const [calendar, setCalendar] = React.useState(false);
  const [loading, setLoading] = React.useState(false);
  return h('main', {style: {margin: 100, width: 320}},
    h(OptionSelect, {id: 'model', 'aria-label': 'Model', value: value === 'flash' ? value : '',
      options: [{value: 'flash', label: 'Flash'}], onChange: setValue}),
    h(DropdownMenu, null,
      h(DropdownTrigger, {render: h(Button, null, 'Actions')}),
      h(DropdownContent, null, h(MenuItem, {index: 0, label: 'Export results', onSelect: () => setValue('export')}))),
    h(Popover, {open: calendar, onOpenChange: setCalendar},
      h(PopoverTrigger, {id: 'date'}, 'Date'),
      h(PopoverContent, {id: 'dates', align: 'start'}, h(Calendar, {mode: 'single', onSelect: date => {
        setValue([date.getFullYear(), date.getMonth()+1, date.getDate()].map(n => String(n).padStart(2,'0')).join('-'));
        setCalendar(false);
      }}))),
    h(Button, {onClick: () => setOpen(true)}, 'Open dialog'),
    h(Dialog, {open, onOpenChange: setOpen}, h(DialogContent, null,
      h(DialogTitle, null, 'Test dialog'), 'Dialog content',
      h(Button, {onClick: () => {setValue('confirmed'); setOpen(false);}}, 'OK'))),
    h('div', {style: {marginTop: 220}},
      h(Tooltip, {
        delayDuration: 0,
        content: h('div', null,
          h('div', {style: {whiteSpace: 'pre-line'}}, LONG_TOOLTIP_DETAIL),
          h('div', null, 'Last seen: 2026-12-23 18:39')),
      }, h('span', {id: 'offline-badge', tabIndex: 0}, 'Offline'))),
    h('div', {style: {marginTop: 12, display: 'flex', gap: 8}},
      h(Button, {id: 'refresh-btn', variant: 'secondary', loading, onClick: () => setLoading(true)}, 'Refresh'),
      h('button', {id: 'finish-refresh', type: 'button', onClick: () => setLoading(false)}, 'Finish refresh')),
    h('output', {'data-testid': 'selection'}, value));
}
createRoot(document.getElementById('root')).render(h(App));
"""
BUILD = """
require(process.argv[1]).build({
  stdin: {contents: process.argv[2], resolveDir: process.argv[3]},
  bundle: true, write: false, platform: 'browser',
  define: {'process.env.NODE_ENV': '"production"'},
}).then(result => process.stdout.write(result.outputFiles[0].text))
  .catch(error => {console.error(error); process.exit(1);});
"""


def production_css(*pages):
    """Compile the same layers as main.tsx without writing the server embed tree."""
    script = """
import { build } from 'vite';
const input = ['src/app.css', 'src/theme/layers.css', ...process.argv.slice(1)];
const result = await build({logLevel: 'error', build: {
  write: false, rollupOptions: {input},
}});
for (const asset of result.output) if (asset.fileName.endsWith('.css')) process.stdout.write(asset.source);
"""
    return subprocess.run(
        ["node", "--input-type=module", "-e", script, *pages],
        cwd=UI, check=True, stdout=subprocess.PIPE, text=True,
    ).stdout


class ReducedMotionPopups(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.bundle = subprocess.run(
            ["node", "-e", BUILD, str(UI / "node_modules/esbuild"), FIXTURE, str(UI)],
            check=True, capture_output=True, text=True,
        ).stdout
        cls.css = production_css()
        cls.playwright = sync_playwright().start()
        chrome = os.environ.get("CHROME_PATH") or None
        cls.browser = cls.playwright.chromium.launch(
            executable_path=chrome,
            channel=None if chrome else (os.environ.get("UI_BROWSER_CHANNEL") or None),
        )

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.playwright.stop()

    def assert_popup(self, page, selector, anchor=None):
        popup = page.locator(selector)
        expect(popup).to_be_visible()
        # Visibility alone accepts an offscreen popup. Require real geometry
        # near the trigger, without a resize event that could mask first-open bugs.
        page.wait_for_function(
            """({selector, anchor}) => {
              const el = document.querySelector(selector);
              if (!el) return false;
              const r = el.getBoundingClientRect();
              if (!(r.width > 0 && r.height > 0 && r.left >= 0 && r.top >= 0 &&
                    r.right <= innerWidth && r.bottom <= innerHeight)) return false;
              if (!anchor) return true;
              const a = document.querySelector(anchor).getBoundingClientRect();
              return Math.abs(r.left - a.left) < 20 && Math.abs(r.top - a.bottom) < 20;
            }""",
            arg={"selector": selector, "anchor": anchor}, timeout=3000,
        )

    def exercise(self, motion):
        page = self.browser.new_page(
            reduced_motion=motion, viewport={"width": 1317, "height": 799},
        )
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        try:
            page.set_content('<!doctype html><html><head></head><body><div id="root"></div></body></html>')
            page.add_style_tag(content=self.css)
            page.add_script_tag(content=self.bundle)
            for _ in range(2):
                page.get_by_role("combobox", name="Model").click()
                self.assert_popup(page, "[role=listbox]", "#model")
                page.get_by_role("option", name="Flash", exact=True).click()
                expect(page.get_by_test_id("selection")).to_have_text("flash")

            page.get_by_role("button", name="Actions", exact=True).click()
            self.assert_popup(page, "[role=menu]")
            page.get_by_role("menuitem", name="Export results").click()
            expect(page.get_by_test_id("selection")).to_have_text("export")

            page.get_by_role("button", name="Date", exact=True).click()
            self.assert_popup(page, "#dates", "#date")
            page.locator('[data-day$="-15"]').click()
            expect(page.get_by_test_id("selection")).to_have_text(re.compile(r"\d{4}-\d{2}-15"))

            page.get_by_role("button", name="Open dialog").click()
            self.assert_popup(page, '[role=dialog][data-placement=center]')
            page.get_by_role("button", name="OK", exact=True).click()
            expect(page.get_by_role("dialog")).not_to_be_visible()
            expect(page.get_by_test_id("selection")).to_have_text("confirmed")
            self.assertEqual(errors, [])
        finally:
            page.close()

    def exercise_button_spinner(self, motion):
        page = self.browser.new_page(
            reduced_motion=motion, viewport={"width": 1317, "height": 799},
        )
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        try:
            page.set_content('<!doctype html><html><head></head><body><div id="root"></div></body></html>')
            page.add_style_tag(content=self.css)
            page.add_script_tag(content=self.bundle)
            refresh = page.locator("#refresh-btn")
            expect(refresh).to_be_enabled()
            expect(refresh.locator('path[pathLength="100"]')).to_have_count(0)
            refresh.click()
            expect(refresh).to_be_disabled()
            expect(refresh).to_have_attribute("aria-busy", "true")
            spinner = refresh.locator('path[pathLength="100"]')
            expect(spinner).to_have_count(1)
            samples = page.evaluate("""async () => {
              const path = document.querySelector('#refresh-btn path[pathLength="100"]');
              const read = () => {
                const cs = getComputedStyle(path);
                const anims = path.getAnimations().map((a) => ({
                  name: a.animationName || '',
                  playState: a.playState,
                }));
                return {
                  animationName: cs.animationName,
                  animationDuration: cs.animationDuration,
                  animationIterationCount: cs.animationIterationCount,
                  offset: cs.strokeDashoffset,
                  dasharray: cs.strokeDasharray,
                  anims,
                };
              };
              const out = [];
              for (let i = 0; i < 3; i++) {
                await new Promise((r) => setTimeout(r, 150));
                out.push(read());
              }
              return out;
            }""")
            if motion == "no-preference":
                self.assertEqual(len(samples[0]["anims"]), 2, samples)
                self.assertEqual(
                    sorted(a["name"] for a in samples[0]["anims"]),
                    ["spinner-dash", "spinner-move"],
                    samples,
                )
                self.assertTrue(
                    all(a["playState"] == "running" for a in samples[0]["anims"]),
                    samples,
                )
                offsets = {s["offset"] for s in samples}
                dasharrays = {s["dasharray"] for s in samples}
                self.assertGreater(len(offsets), 1, f"expected changing strokeDashoffset: {samples}")
                self.assertGreater(len(dasharrays), 1, f"expected changing strokeDasharray: {samples}")
            else:
                self.assertEqual(samples[-1]["animationIterationCount"], "1", samples)
                self.assertTrue(
                    all(a["playState"] != "running" for a in samples[-1]["anims"]),
                    f"expected no continuously running animation under reduced motion: {samples}",
                )
                self.assertEqual(len({s["offset"] for s in samples}), 1, samples)

            page.locator("#finish-refresh").click()
            expect(refresh).to_be_enabled()
            expect(refresh).not_to_have_attribute("aria-busy", "true")
            expect(spinner).to_have_count(0)
            self.assertEqual(errors, [])
        finally:
            page.close()

    def test_normal_motion(self):
        self.exercise("no-preference")

    def test_reduced_motion(self):
        self.exercise("reduce")

    def test_tooltip_wraps_long_unbroken_tokens(self):
        for motion in ("no-preference", "reduce"):
            with self.subTest(motion=motion):
                page = self.browser.new_page(
                    reduced_motion=motion, viewport={"width": 1317, "height": 799},
                )
                errors = []
                page.on("pageerror", lambda error: errors.append(str(error)))
                try:
                    page.set_content('<!doctype html><html><head></head><body><div id="root"></div></body></html>')
                    page.add_style_tag(content=self.css)
                    page.add_script_tag(content=self.bundle)
                    page.locator("#offline-badge").hover()
                    tip = page.get_by_role("tooltip")
                    expect(tip).to_be_visible()
                    page.wait_for_function(
                        """() => {
                          const el = document.querySelector('[role="tooltip"]');
                          if (!el) return false;
                          const r = el.getBoundingClientRect();
                          return r.width > 0 && r.height > 0 && getComputedStyle(el).opacity === '1';
                        }""",
                        timeout=3000,
                    )
                    metrics = page.evaluate("""() => {
                      const tip = document.querySelector('[role="tooltip"]');
                      const tipRect = tip.getBoundingClientRect();
                      const cs = getComputedStyle(tip);
                      const contentRight = tipRect.right
                        - parseFloat(cs.borderRightWidth || '0')
                        - parseFloat(cs.paddingRight || '0');
                      let maxTextRight = -Infinity;
                      let rectCount = 0;
                      const lineTops = new Set();
                      const walker = document.createTreeWalker(tip, NodeFilter.SHOW_TEXT);
                      let node;
                      while ((node = walker.nextNode())) {
                        if (!node.textContent || !node.textContent.trim()) continue;
                        const range = document.createRange();
                        range.selectNodeContents(node);
                        for (const rect of range.getClientRects()) {
                          if (rect.width <= 0 || rect.height <= 0) continue;
                          rectCount += 1;
                          lineTops.add(Math.round(rect.top));
                          if (rect.right > maxTextRight) maxTextRight = rect.right;
                        }
                      }
                      return {
                        overflowWrap: cs.overflowWrap,
                        clientWidth: tip.clientWidth,
                        scrollWidth: tip.scrollWidth,
                        boxWidth: tipRect.width,
                        contentRight,
                        maxTextRight,
                        rectCount,
                        lineCount: lineTops.size,
                        inViewport: tipRect.left >= 0 && tipRect.top >= 0 && tipRect.right <= innerWidth && tipRect.bottom <= innerHeight,
                      };
                    }""")
                    self.assertEqual(metrics["overflowWrap"], "anywhere", metrics)
                    self.assertGreater(metrics["rectCount"], 0, metrics)
                    self.assertGreater(metrics["lineCount"], 4, metrics)
                    self.assertLessEqual(metrics["scrollWidth"], metrics["clientWidth"] + 1, metrics)
                    self.assertLessEqual(metrics["maxTextRight"], metrics["contentRight"] + 1, metrics)
                    self.assertLessEqual(metrics["boxWidth"], 321, metrics)
                    self.assertTrue(metrics["inViewport"], metrics)
                    self.assertEqual(errors, [])
                finally:
                    page.close()

    def test_button_loading_spinner_normal_motion(self):
        self.exercise_button_spinner("no-preference")

    def test_button_loading_spinner_reduced_motion(self):
        self.exercise_button_spinner("reduce")


if __name__ == "__main__":
    unittest.main()
