#!/usr/bin/env python3
"""The date-time range picker (ui/src/ui-kit/DateTimeRange.tsx) on every page it filters.

A throwaway server with its own database and system Chrome; no GPU, no agent and
no mocked API. What is asserted is what the console asks the server for: opening,
pressing days and mistyping ask for nothing, applying asks for exactly the range
shown. The deployment pages' own picker needs a running deployment and is covered
by deployment_detail_timerange.py.

E2E standard: test/e2e/browser-e2e-testing-standard.md
Run: python3 test/e2e/time_range_picker.py [--locale zh]
"""
from __future__ import annotations

import argparse
from datetime import datetime, timedelta
import json
from pathlib import Path
import re
import tempfile
from urllib.parse import parse_qs, urlsplit
from zoneinfo import ZoneInfo

from playwright.sync_api import expect, sync_playwright

from local_browser_fixture import ADMIN_PASSWORD, LocalServer, ROOT

# Not the server's zone, so a time read on the wrong clock is seen.
ZONE = "America/New_York"


def check(condition, description):
    if not condition:
        raise AssertionError(description)


def strings(locale, name):
    return json.loads((ROOT / "ui/src/i18n/locales" / locale / f"{name}.json").read_text())


def millis(text):
    return int(datetime.fromisoformat(text).replace(tzinfo=ZoneInfo(ZONE)).timestamp() * 1000)


def spaced(label):
    """antd puts a space inside a two-character Chinese button."""
    return re.compile("^" + r"\s*".join(map(re.escape, label)) + "$")


class Picker:
    def __init__(self, page, label, words):
        self.page, self.words = page, words
        self.trigger = page.get_by_role("button", name=re.compile(rf"^{re.escape(label)}: "))
        self.panel = page.locator('[data-slot="date-time-range"]')
        self.start, self.end = (self.panel.get_by_role("textbox").nth(i) for i in (0, 1))

    def button(self, key):
        return self.panel.get_by_role("button", name=self.words[key], exact=True)

    def open(self):
        if self.trigger.get_attribute("aria-expanded") != "true":
            self.trigger.click()
        expect(self.panel).to_be_visible()
        box, view = self.panel.bounding_box(), self.page.viewport_size
        check(box["x"] >= 0 and box["x"] + box["width"] <= view["width"], f"the picker leaves the {view['width']}px page: {box}")
        check(box["y"] >= 0 and box["y"] + box["height"] <= view["height"], f"the picker ends below the page: {box}")
        self.button("apply").scroll_into_view_if_needed()
        expect(self.button("apply")).to_be_in_viewport(ratio=1)

    def fill(self, start, end):
        self.start.fill(start)
        self.end.fill(end)

    def refused(self, message):
        expect(self.panel.get_by_text(message, exact=True)).to_be_visible()
        expect(self.button("apply")).to_be_disabled()
        self.end.press("Enter")
        expect(self.panel).to_be_visible()


def asked(calls, path):
    return [query for seen, query in calls if seen == path]


def answers(path, start=None):
    """The server's answer on path, for a range that begins at start if one is given."""
    def match(response):
        url = urlsplit(response.url)
        return url.path.startswith(path) and (start is None or parse_qs(url.query).get("from") == [str(start)])
    return match


def exercise_common(page, picker, calls, words):
    """What the picker does everywhere, on the monitor page."""
    before = len([1 for _, query in calls if "from" in query])
    picker.open()
    picker.end.fill("2026-02-31 10:00")
    picker.refused(words["invalidValue"])
    picker.fill("2026-01-02 10:00", datetime.now(ZoneInfo(ZONE)).strftime("%Y-%m-%d %H:%M"))
    picker.refused(words["tooEarly"].replace("{{time}}", (datetime.now(ZoneInfo(ZONE)) - timedelta(days=30)).strftime("%Y-%m-%d 00:00")))
    now = datetime.now(ZoneInfo(ZONE))
    hour_ago = (now - timedelta(hours=1)).strftime("%Y-%m-%d %H:%M")
    picker.fill(hour_ago, hour_ago)
    picker.refused(words["endNotAfterStart"])
    picker.fill(hour_ago, (now + timedelta(days=1)).strftime("%Y-%m-%d %H:%M"))
    expect(picker.end).to_have_attribute("aria-invalid", "true")
    expect(picker.button("apply")).to_be_disabled()
    tomorrow = page.locator(f'button[data-day="{(now + timedelta(days=1)).strftime("%Y-%m-%d")}"]')
    if tomorrow.count():
        expect(tomorrow).to_be_disabled()
    page.keyboard.press("Escape")
    expect(picker.panel).to_have_count(0)
    expect(picker.trigger).to_be_focused()
    # Days pressed, then cancelled.
    picker.open()
    yesterday = (now - timedelta(days=1)).strftime("%Y-%m-%d")
    if not page.locator(f'button[data-day="{yesterday}"]').count():
        page.locator('[data-slot="date-time-range"] nav button').first.click()
    page.locator(f'button[data-day="{yesterday}"]').click()
    check(picker.start.input_value().startswith(yesterday), "the first day pressed is not the start")
    expect(picker.button("apply")).to_be_enabled()
    picker.button("cancel").click()
    expect(picker.panel).to_have_count(0)
    check(len([1 for _, query in calls if "from" in query]) == before, "a range that was not applied was asked for")


def apply(picker, start, end):
    picker.open()
    picker.fill(start, end)
    picker.end.press("Enter")
    expect(picker.panel).to_have_count(0)
    expect(picker.trigger).to_have_text(f"{start} – {end}")


def run(page, base, locale, shot):
    words, calls = strings(locale, "dateRange"), []
    monitoring, logs, analytics, settings, auth = (strings(locale, name) for name in ("monitoring", "logs", "analytics", "settings", "auth"))
    page.on("request", lambda request: calls.append((urlsplit(request.url).path, {k: v[0] for k, v in parse_qs(urlsplit(request.url).query).items()})))
    errors = []
    page.on("pageerror", lambda error: errors.append(str(error)))
    page.goto(base + "/monitor")
    page.get_by_role("textbox", name=auth["username"], exact=True).fill("admin")
    page.get_by_label(auth["password"], exact=True).fill(ADMIN_PASSWORD)
    page.get_by_role("button", name=spaced(auth["submit"])).click()

    now = datetime.now(ZoneInfo(ZONE))
    start, end = ((now - timedelta(hours=h)).strftime("%Y-%m-%d %H:%M") for h in (3, 1))
    picker = Picker(page, monitoring["range"]["pick"], words)
    expect(picker.trigger).to_have_text(words["choose"])
    exercise_common(page, picker, calls, words)
    calls.clear()
    with page.expect_response(answers("/api/v1/monitor", millis(start))):
        apply(picker, start, end)
    page.wait_for_url(f"**/monitor?from={millis(start)}&to={millis(end)}")
    ranged = [query for path, query in calls if path.startswith("/api/v1/monitor") and "from" in query]
    check(ranged and all((q["from"], q["to"]) == (str(millis(start)), str(millis(end))) for q in ranged), f"monitor asked for {ranged}")
    page.reload()
    expect(picker.trigger).to_have_text(f"{start} – {end}")
    picker.open()
    shot("monitor")
    page.keyboard.press("Escape")
    for width, height in ((390, 844), (320, 568)):
        page.set_viewport_size({"width": width, "height": height})
        picker.open()
        sideways = picker.panel.evaluate("el => el.scrollWidth - el.clientWidth")
        check(sideways <= 1, f"the picker is cut off by {sideways}px at {width}px")
        shot(f"monitor-{width}")
        page.keyboard.press("Escape")
        expect(picker.panel).to_have_count(0)
    page.set_viewport_size({"width": 1440, "height": 900})

    with page.expect_response(answers("/api/v1/logs/search")):
        page.goto(base + "/logs")
    # antd draws the chosen option over its own input, so its box is what is pressed.
    select = page.get_by_role("combobox", name=logs["search"]["rangeLabel"], exact=True)
    calls.clear()
    select.click()
    page.get_by_role("option", name=logs["range"]["custom"], exact=True).click()
    picker = Picker(page, logs["range"]["custom"], words)
    expect(picker.trigger).to_have_text(words["choose"])
    expect(picker.panel).to_be_visible()
    picker.button("cancel").click()
    expect(picker.trigger).to_have_count(0)
    expect(select).to_have_text(logs["range"]["24h"])
    select.click()
    page.get_by_role("option", name=logs["range"]["custom"], exact=True).click()
    expect(picker.panel).to_be_visible()
    check(not asked(calls, "/api/v1/logs/search"), "choosing the custom range searched before a range was given")
    start_s, end_s = start + ":05", end + ":59"
    with page.expect_request(lambda request: urlsplit(request.url).path == "/api/v1/logs/search") as search:
        apply(picker, start_s, end_s)
    query = parse_qs(urlsplit(search.value.url).query)
    check((query["from"], query["to"]) == ([str(millis(start_s))], [str(millis(end_s))]), f"logs asked for {query}")
    picker.open()
    preset, chosen = select.bounding_box(), picker.trigger.bounding_box()
    check(chosen["x"] - preset["x"] - preset["width"] >= 8 and abs(chosen["y"] - preset["y"]) <= 1, f"the picker is not lined up with the presets: {preset} {chosen}")
    shot("logs")
    page.keyboard.press("Escape")

    with page.expect_response(answers("/api/v1/analytics/usage")):
        page.goto(base + "/analytics/usage?range=7d")
    picker = Picker(page, analytics["toolbar"]["custom"], words)
    expect(picker.trigger).to_be_visible()
    calls.clear()
    day = (now - timedelta(days=2)).strftime("%Y-%m-%d")
    with page.expect_response(answers("/api/v1/analytics/usage")):
        apply(picker, f"{day} 03:00", f"{day} 15:00")
    page.wait_for_url("**range=custom**")
    usage = [query for path, query in calls if path.startswith("/api/v1/analytics") and "from" in query]
    check(usage and all(int(q["to"]) - int(q["from"]) == 12 * 3_600_000 for q in usage), f"analytics asked for {usage}")
    page.reload()
    expect(picker.trigger).to_have_text(f"{day} 03:00 – {day} 15:00")
    # Days alone, the later one first, make the same range as the other way round.
    picker.open()
    earlier = (now - timedelta(days=4)).strftime("%Y-%m-%d")
    picker.start.fill(f"{day} 03:00")
    picker.start.focus()
    for pressed in (day, earlier):
        if not page.locator(f'button[data-day="{pressed}"]').count():
            page.locator('[data-slot="date-time-range"] nav button').first.click()
        page.locator(f'button[data-day="{pressed}"]').click()
    with page.expect_response(answers("/api/v1/analytics/usage")):
        picker.button("apply").click()
    expect(picker.trigger).to_have_text(f"{earlier} 03:00 – {day} 15:00")
    shot("analytics")

    bundle = settings["diagnostics"]["bundle"]
    page.goto(base + "/settings#diagnostics")
    page.locator("#diagnostics-bundle [role=combobox]").first.click()
    page.get_by_role("option", name=bundle["custom"], exact=True).click()
    picker = Picker(page, bundle["range"], words)
    apply(picker, start_s, end_s)
    shot("diagnostics")
    page.get_by_role("button", name=spaced(bundle["start"])).click()
    with page.expect_response(lambda r: r.request.method == "POST" and "diagnostics" in urlsplit(r.url).path) as posted:
        page.locator("[role=dialog] button:last-child").click()
    body = posted.value.request.post_data_json
    check(posted.value.ok, f"the bundle was refused: {posted.value.status}")
    check([int(datetime.fromisoformat(body[k].replace("Z", "+00:00")).timestamp() * 1000) for k in ("from", "to")] == [millis(start_s), millis(end_s)], f"the bundle covers {body}")
    check(not errors, f"page errors: {errors}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/gpuworks")
    parser.add_argument("--locale", choices=["en", "zh"], default="en")
    parser.add_argument("--out", type=Path, help="keep screenshots here")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="gpuworks-time-range-") as work:
        out = args.out or Path(work) / "shots"
        out.mkdir(parents=True, exist_ok=True)
        server = LocalServer(args.server_bin, Path(work))
        server.require_binary()
        try:
            server.start()
            with sync_playwright() as play:
                browser = play.chromium.launch(channel="chrome", headless=True)
                context = browser.new_context(viewport={"width": 1440, "height": 900}, timezone_id=ZONE, locale="zh-CN" if args.locale == "zh" else "en-US")
                page = context.new_page()
                page.set_default_timeout(10_000)
                try:
                    run(page, server.base, args.locale, lambda name: page.screenshot(path=out / f"{name}.png", animations="disabled"))
                except Exception:
                    page.screenshot(path=out / "failure.png")
                    print(f"failed at {urlsplit(page.url).path}")
                    raise
                finally:
                    context.close()
                    browser.close()
        finally:
            check(server.stop(), "the server did not stop")
    print("PASS: date-time range picker on monitor, logs, analytics and diagnostics")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
