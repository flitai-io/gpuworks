#!/usr/bin/env python3
"""Chromium geometry regression for last-row highlights. Build the UI first."""
import os
import re
import subprocess
import unittest

from playwright.sync_api import expect, sync_playwright

from agent_upgrade_results_layout import FIXTURE as UPGRADE_RESULTS
from reduced_motion import BUILD, UI


def frame_widths(frame):
    return frame.evaluate("""el => {
        const css = getComputedStyle(el);
        const borders = parseFloat(css.borderLeftWidth) + parseFloat(css.borderRightWidth);
        return {available: el.clientWidth, gutter: el.offsetWidth - borders - el.clientWidth};
    }""")


class TableHoverLayout(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        fixture = ("if (location.pathname === '/upgrade') {" + UPGRADE_RESULTS
                   + "} else { require('./tests/fixtures/tableHover.tsx'); }")
        cls.bundle = subprocess.check_output(
            ["node", "-e", BUILD, str(UI / "node_modules/esbuild"), fixture, str(UI)], text=True, cwd=UI,
        )
        dist = UI.parent / "internal/server/webui/dist"
        css_path = re.search(r'href="(/assets/index-[^"]+\.css)"', (dist / "index.html").read_text())
        cls.css = (dist / css_path.group(1).lstrip("/")).read_text()
        pw = sync_playwright().start()
        cls.addClassCleanup(pw.stop)
        chrome = os.environ.get("CHROME_PATH")
        cls.browser = pw.chromium.launch(
            executable_path=chrome, channel=None if chrome else os.environ.get("UI_BROWSER_CHANNEL"),
            ignore_default_args=["--hide-scrollbars"],
        )
        cls.addClassCleanup(cls.browser.close)

    def test_last_row_highlight_keeps_the_table_width(self):
        # These sizes expose fractional row bounds in each component's layout.
        for case, font in [("resources", 18), ("provider", 18), ("upgrade", 17), ("rollout", 17), ("operation", 19)]:
            with self.subTest(table=case, font=font), self.browser.new_page(viewport={"width": 1280, "height": 780}) as page:
                page.context.new_cdp_session(page).send("Page.setFontSizes", {"fontSizes": {"standard": font}})
                page.route("http://table-layout.test/" + case, lambda route: route.fulfill(
                    content_type="text/html", body='<!doctype html><html lang="zh"><body><div id="root"></div></body></html>',
                ))
                page.goto("http://table-layout.test/" + case)
                page.add_style_tag(content=self.css)
                expect(page.locator("html")).to_have_css("font-size", f"{font}px")
                page.add_script_tag(content=self.bundle)
                if case == "operation":
                    page.get_by_role("button", name="确认卸载").click()
                    expect(page.get_by_text("已从集群卸载", exact=True)).to_be_visible()

                frame = page.locator('[data-slot="table-container"]')
                expect(frame).to_have_css("overflow-x", "auto")
                last = frame.locator('tbody tr[data-proximity-index]').last
                last.scroll_into_view_if_needed()
                highlight = frame.locator(":scope > .bg-hover")
                expect(highlight).to_have_count(0)
                before = frame_widths(frame)
                self.assertEqual(before["gutter"], 0)

                last.locator("td").first.hover()
                expect(last).to_be_in_viewport()
                expect(last).to_have_class(re.compile(r"\bis-active\b"))
                expect(highlight).to_be_visible()
                expect(highlight).to_have_css("opacity", "1")
                self.assertEqual(frame_widths(frame), before, "hover changed the gutter or available width")


if __name__ == "__main__":
    unittest.main()
