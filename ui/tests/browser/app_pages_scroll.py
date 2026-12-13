#!/usr/bin/env python3
"""The mouse wheel scrolls the app pages wherever the pointer is.

The app pages (app center, my apps, an instance, a job run) grow with their
content and the console's document scrolls, as on every other console page.
Their content panel once stayed a scroll container that could not scroll,
with overscroll-behavior: contain, so the wheel did nothing over the cards
and scrolled the page only beside the scrollbar. Real Chromium, the built
production CSS and the real page components with offline API fixtures; no
management server. Build the UI first (make ui), then run
make test-ui-app-pages-scroll.
"""
import os
import subprocess
import unittest
from urllib.parse import urlparse

from playwright.sync_api import expect, sync_playwright
from reduced_motion import BUILD, UI

FIXTURE = r"""
const React = require('react');
const {createRoot} = require('react-dom/client');
const {MemoryRouter, Route, Routes} = require('react-router-dom');
const {I18nextProvider} = require('react-i18next');
const {appsApi} = require('./src/appsApi');
const {catalogEntry, instance} = require('./tests/helpers/appFixtures');
const CatalogPage = require('./src/pages/apps/AppCatalogPage').default;
const InstancesPage = require('./src/pages/apps/AppInstancesPage').default;
const h = React.createElement;
const entries = Array.from({length: 9}, (_, i) => catalogEntry({
  name: `app-${i}`, title: {en: `App ${i}`, zh: `应用 ${i}`},
  description: {en: `What app ${i} does, in one line.`, zh: `应用 ${i} 做什么。`},
}));
const instances = Array.from({length: 30}, (_, i) => instance({id: `inst-${i}`, name: `instance-${i}`, app: `app-${i % 9}`}));
appsApi.catalog = async () => ({items: entries});
appsApi.instances = async () => ({items: instances});
const path = new URLSearchParams(location.search).get('path') || '/apps/catalog';
const i18n = require('i18next').createInstance();
i18n.init({lng: 'en', defaultNS: 'apps', interpolation: {escapeValue: false}, resources: {en: {
  apps: require('./src/i18n/locales/en/apps.json'), common: require('./src/i18n/locales/en/common.json'),
}}}).then(() => createRoot(document.getElementById('root')).render(h(I18nextProvider, {i18n},
  h(MemoryRouter, {initialEntries: [path]}, h('main', {style: {marginLeft: 208, padding: 24, minWidth: 0}},
    h(Routes, null,
      h(Route, {path: '/apps/catalog', element: h(CatalogPage, {pollMs: 0})}),
      h(Route, {path: '/apps/instances', element: h(InstancesPage)})))))));
"""


class AppPagesScroll(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.bundle = subprocess.run(
            ["node", "-e", BUILD, str(UI / "node_modules/esbuild"), FIXTURE, str(UI)],
            capture_output=True, text=True, check=True,
        ).stdout
        css_files = list((UI.parent / "internal/server/webui/dist/assets").glob("*.css"))
        if not css_files:
            raise RuntimeError("Run make ui first")
        cls.css = "\n".join(path.read_text() for path in css_files)
        cls.playwright = sync_playwright().start()
        chrome = os.environ.get("CHROME_PATH")
        cls.browser = cls.playwright.chromium.launch(
            headless=True, executable_path=chrome,
            channel=None if chrome else os.environ.get("UI_BROWSER_CHANNEL"),
        )

    @classmethod
    def tearDownClass(cls):
        cls.browser.close()
        cls.playwright.stop()

    def render(self, path):
        page = self.browser.new_page(viewport={"width": 1440, "height": 480})
        self.addCleanup(page.close)

        def route(request):
            url = urlparse(request.request.url)
            if url.path == "/":
                request.fulfill(content_type="text/html", body='<!doctype html><div id="root"></div>')
            else:
                request.abort()

        page.route("**/*", route)
        page.goto("http://app-pages.test/?path=" + path)
        page.add_style_tag(content=self.css)
        page.add_script_tag(content=self.bundle)
        return page

    def assert_wheel_scrolls_the_document(self, page, points):
        self.assertGreater(page.evaluate("document.scrollingElement.scrollHeight - innerHeight"), 200, "the page must be taller than the window")
        for name, x, y in points:
            with self.subTest(at=name):
                page.evaluate("document.scrollingElement.scrollTop = 0")
                page.mouse.move(x, y)
                page.mouse.wheel(0, 200)
                page.wait_for_function("document.scrollingElement.scrollTop > 0", timeout=3000)
                # Nothing inside the page took the wheel for itself.
                self.assertEqual(page.evaluate("""() => [...document.querySelectorAll('[data-slot=page-body], [data-slot=page-content]')]
                    .filter(el => el.scrollTop > 0).length"""), 0)

    def test_the_wheel_scrolls_the_app_center_over_the_cards(self):
        page = self.render("/apps/catalog")
        cards = page.get_by_role("article")
        expect(cards).to_have_count(9)
        first, second = cards.nth(0).bounding_box(), cards.nth(1).bounding_box()
        width = page.viewport_size["width"]
        self.assert_wheel_scrolls_the_document(page, [
            ("a card", first["x"] + first["width"] / 2, first["y"] + 40),
            ("between cards", (first["x"] + first["width"] + second["x"]) / 2, first["y"] + 40),
            ("the right edge", width - 8, first["y"] + 40),
        ])

    def test_the_wheel_scrolls_my_apps_over_the_table(self):
        page = self.render("/apps/instances")
        expect(page.get_by_text("instance-0", exact=True).first).to_be_visible()
        box = page.locator("[data-slot=page-body]").bounding_box()
        self.assert_wheel_scrolls_the_document(page, [("the table", box["x"] + box["width"] / 2, 300)])


if __name__ == "__main__":
    unittest.main()
