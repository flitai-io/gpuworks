#!/usr/bin/env python3
"""Browser component regression for popup geometry under reduced motion.

Run `make test-ui-motion` with UI dependencies, Python Playwright and its
Chromium installed. Uses the real Zeron components and application CSS;
no server, network fixtures or GPU are involved. This checks shared layout,
not the management API or a complete product workflow.
"""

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
const {Calendar} = require('./src/components/ui/calendar');
const h = React.createElement;
function App() {
  const [value, setValue] = React.useState('none');
  const [open, setOpen] = React.useState(false);
  const [calendar, setCalendar] = React.useState(false);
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
        cls.browser = cls.playwright.chromium.launch()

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

    def test_normal_motion(self):
        self.exercise("no-preference")

    def test_reduced_motion(self):
        self.exercise("reduce")


if __name__ == "__main__":
    unittest.main()
