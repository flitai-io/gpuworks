"""Field inventory and field-level saves for the branding card.

Product name, header title, and sign-in text are optional textboxes with empty
stored defaults. The logo is an optional file input. Reading them sends no PATCH.
"""
import base64
import re
from urllib.parse import urlsplit

from playwright.sync_api import TimeoutError as PlaywrightTimeout, expect

from platform_token_read_revoke import button, check

_TEXT = (
    ("consoleTitle", "input", 64, "console_title"),
    ("productName", "input", 32, "product_name"),
    ("loginDescription", "textarea", 200, "login_description"),
)
# A field with help keeps its label and the help button in a row of their own.
_FIELD = r".gap-1\.5:has(label[for^=branding-])"
_ACCEPT = "image/png,image/jpeg,image/webp,image/svg+xml"


def saved_branding(doc):
    check(set(doc) == set(_EMPTY), "GET branding must contain only the seven writable fields")
    return doc


def check_branding_options(doc):
    choices = doc["theme_colors"]
    check(choices == ["sky", "turquoise", "grass", "olive", "amber", "cinnabar", "violet", "iris"],
          f"unexpected theme colours: {choices}")
    modes = doc["theme_modes"]
    check(modes == ["light", "dark", "system"], f"unexpected theme modes: {modes}")


def exercise_branding_field_inventory(card, branding, patches, placeholders, initial):
    """Register every branding field before any value is typed."""
    baseline = len(patches)
    expect(card.locator(_FIELD)).to_have_count(4)
    check(card.locator("input[type='password'], [role=switch]").count() == 0,
          "the branding card has a secret or a switch")
    fields = []
    for key, selector, limit, request_field in _TEXT:
        label = branding[key]
        item = card.locator(_FIELD).filter(has_text=label).first
        expect(item).to_be_visible()
        control = item.locator(selector).first
        expect(control).to_be_visible()
        expect(control).to_have_value("")
        expect(control).to_have_attribute("placeholder", placeholders[key])
        expect(control).to_have_attribute("maxlength", str(limit))
        check(item.locator("[required], [aria-required=true]").count() == 0, f"{label} is required")
        check(control.get_attribute("aria-required") is None, f"{label} is required")
        expect(item.get_by_text(f"0 / {limit}", exact=True)).to_be_visible()
        check(item.locator("[role=spinbutton], [role=slider]").count() == 0, f"{label} has a unit")
        fields.append({
            "label": label, "type": "textbox", "required": False, "default": "",
            "unit": None, "max_length": limit, "conditional": False,
            "placeholder": placeholders[key], "request_field": request_field,
        })
    logo_item = card.locator(_FIELD).filter(has_text=branding["logo"]).first
    expect(logo_item).to_be_visible()
    upload = logo_item.locator("input[type='file']")
    expect(upload).to_have_count(1)
    expect(upload).to_have_attribute("accept", _ACCEPT)
    # The upload icon's accessible name is "upload", so the button name is not
    # the label alone.
    expect(logo_item.get_by_role(
        "button", name=re.compile(re.escape(branding["uploadLogo"])))).to_be_visible()
    check(logo_item.locator("[required], [aria-required=true]").count() == 0, "the logo is required")
    check(logo_item.get_by_role("button", name=branding["restoreDefault"], exact=True).count() == 0,
          "restore shows while the logo is empty")
    check(logo_item.locator("[role=spinbutton], [role=slider]").count() == 0, "the logo has a unit")
    fields.append({
        "label": branding["logo"], "type": "file", "required": False, "default": "",
        "unit": None, "accept": _ACCEPT, "conditional": False,
        "hidden_until_set": branding["restoreDefault"], "request_field": "logo",
    })
    expect(card.locator(".branding-logo-pair")).to_have_count(0)
    fields.append({
        "label": branding["logoDark"], "type": "file", "required": False, "default": "",
        "unit": None, "accept": _ACCEPT, "conditional": True, "request_field": "logo_dark",
    })
    modes = card.get_by_role("radiogroup", name=branding["themeMode"], exact=True).get_by_role("radio")
    expect(modes).to_have_count(3)
    expect(modes.first).to_be_checked()
    fields.append({
        "label": branding["themeMode"], "type": "radio", "required": False, "default": "",
        "unit": None, "conditional": False, "request_field": "theme_mode",
    })
    colors = card.get_by_role("radiogroup", name=branding["themeColor"], exact=True).get_by_role("radio")
    expect(colors).to_have_count(len(branding["themeColors"]))
    expect(colors.first).to_be_checked()
    expect(colors.first).to_have_accessible_name(branding["themeColors"]["sky"])
    fields.append({
        "label": branding["themeColor"], "type": "radio", "required": False, "default": "",
        "unit": None, "conditional": False, "request_field": "theme_color",
    })
    check(len(patches) == baseline, "reading the branding fields sent a PATCH")
    check(set(initial) == {field["request_field"] for field in fields},
          f"the stored branding fields differ from the inventory: {sorted(initial)}")
    check(all(initial[field["request_field"]] == "" for field in fields),
          f"the stored branding defaults are not empty: {initial}")
    return {"fields": fields, "requests": 0, "restore_while_empty": False}


_EMPTY = {"product_name": "", "console_title": "", "login_description": "", "logo": "", "logo_dark": "", "theme_color": "", "theme_mode": ""}


def login(page, server, auth, artifacts):
    page.goto(server.base + "/login")
    # With no configured product name the sign-in page shows the built-in logo
    # and no visible name: ProductName is only rendered once an administrator
    # has set one. The default name reaches the reader through the logo's alt
    # text and the document title, so assert it there rather than as body text.
    expect(page.locator(".auth-brand-panel img.app-brand-logo")).to_have_attribute(
        "alt", "GPUWorks")
    page.get_by_role("textbox", name=auth["username"], exact=True).fill("admin")
    page.get_by_label(auth["password"], exact=True).fill("gpuworks-test-password-2026")
    with page.expect_response(lambda r: urlsplit(r.url).path == "/api/v1/auth/login"
                              and r.request.method == "POST") as logged_in:
        button(page, auth["submit"]).click()
    check(logged_in.value.status == 200, "browser login failed")
    for cookie in page.context.cookies():
        artifacts.remember(cookie["value"])


def check_logo_reload(page, logo_dark):
    """Delay the real response until the sign-in form and reserved space are on screen."""
    held = []
    page.route("**" + BRANDING, lambda route: held.append(route), times=1)
    with page.expect_request(lambda r: urlsplit(r.url).path == BRANDING and r.method == "GET"):
        page.reload()
    expect(page.locator(".auth-form-panel")).to_be_visible()
    panel = page.locator(".auth-brand-panel")
    expect(panel.locator(".app-brand-logo[aria-hidden=true]")).to_have_css("height", "36px")
    expect(panel.locator("img")).to_have_count(0)
    check(len(held) == 1, "branding reload did not share one request")
    held[0].continue_()
    expect(panel.locator("img")).to_have_attribute("src", logo_dark)


def exercise_branding_conflict(page, card, settings, modes, server, auth, artifacts, browser, locale, patches, click_save):
    """Two authenticated sessions edit different fields from stale drafts."""
    baseline = len(patches)
    branding = settings["branding"]
    url = server.base + BRANDING

    def submit(tab, action, patch, expected):
        with tab.expect_response(lambda r: r.url == url and r.request.method == "PATCH") as saved:
            action()
        check(saved.value.request.post_data_json == patch, "save included unedited fields")
        check(branding_doc(saved.value, "save") == expected, "save did not merge edits")
        check(branding_doc(page.request.get(url), "independent read") == expected, "read lost an edit")

    def logo(fill):
        svg = f'<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32"><circle cx="16" cy="16" r="8" fill="{fill}"/></svg>'
        return "data:image/svg+xml;base64," + base64.b64encode(svg.encode()).decode()

    context = browser.new_context(locale="zh-CN" if locale == "zh" else "en-US")
    try:
        other = context.new_page()
        login(other, server, auth, artifacts)
        other.goto(server.base + "/settings")
        other_card = other.locator("#branding")
        other_card.get_by_role("radio", name=modes["dark"], exact=True).check()
        mode = {"theme_mode": "dark"}
        submit(other, other_card.get_by_role("button", name=settings["common"]["save"], exact=True).click,
               mode, {**_EMPTY, **mode})
        expect(card.get_by_role("radio", name=modes["light"], exact=True)).to_be_checked()
        expect(page.locator(".app-brand-name")).to_have_count(0)
        expect(card.locator("img.app-brand-logo")).to_have_attribute("src", "/assets/gpuworks-wordmark.svg")
        check(len(patches) == baseline, "other session counted as a page save")
        card.get_by_role("radio", name=branding["themeColors"]["amber"], exact=True).check()
        color = {"theme_color": "amber"}
        appearance = {**_EMPTY, **mode, **color}
        submit(page, click_save, color, appearance)
        expect(card.get_by_role("radio", name=modes["dark"], exact=True)).to_be_checked()
        expect(page.locator("html")).to_have_attribute("data-theme-color", "amber")

        artwork = {"logo": logo("blue"), "logo_dark": logo("white")}
        check(branding_doc(other.request.patch(url, data=artwork), "other logos") == {**appearance, **artwork},
              "other session did not save both logos")
        expect(card.locator(".branding-logo-pair")).to_have_count(0)
        title = {"console_title": "Open draft"}
        card.get_by_label(branding["consoleTitle"], exact=True).fill(title["console_title"])
        merged = {**appearance, **artwork, **title}
        submit(page, click_save, title, merged)
        expect(page.locator(".app-brand img")).to_have_attribute("src", artwork["logo_dark"])
        expect(page.locator(".app-brand-name")).to_have_text(title["console_title"])
        expect(card.locator("[data-slot=alert][data-status=danger]")).to_have_count(0)
        check(patches[baseline:] == [color, title], "unexpected concurrent saves")
        check(branding_doc(other.request.patch(url, data=_EMPTY), "restore") == _EMPTY, "restore failed")
        page.reload()
        expect(card.get_by_role("radio", name=modes["light"], exact=True)).to_be_checked()
        expect(card.get_by_label(branding["consoleTitle"], exact=True)).to_have_value("")
        expect(page.locator("html")).to_have_attribute("data-theme", "light")
        return {"appearance": appearance, "saved_read": merged, "patches": [color, title]}
    finally:
        context.close()


def exercise_appearance(page, card, settings, modes, menu, general, base, path, patches, click_save):
    """Leaving the card drops both previews. A saved system preference tracks live changes."""
    before = len(patches)
    branding = settings["branding"]
    colors = branding["themeColors"]
    root = page.locator("html")

    def radio(name):
        return card.get_by_role("radio", name=name, exact=True)

    def persisted(expected):
        response = page.request.get(base + path)
        check(response.status == 200 and saved_branding(response.json()) == expected,
              "independent GET differs from expected appearance")

    def save(expected):
        with page.expect_response(lambda r: urlsplit(r.url).path == path and r.request.method == "PATCH") as result:
            click_save()
        response = result.value
        check(response.request.post_data_json == {"theme_mode": expected["theme_mode"]} and response.status == 200
              and saved_branding(response.json()) == expected, "appearance PATCH differs")
        expect(card.get_by_text(branding["previewing"], exact=True)).to_have_count(0)
        persisted(expected)

    radio(modes["dark"]).check()
    radio(colors["amber"]).check()
    expect(root).to_have_attribute("data-theme", "dark")
    expect(root).to_have_attribute("data-theme-color", "amber")
    menu.get_by_role("link", name=settings["page"]["tabs"]["access"], exact=True).click()
    expect(card).to_have_count(0)
    expect(root).to_have_attribute("data-theme", "light")
    expect(page.locator("html[data-theme-color]")).to_have_count(0)
    persisted(_EMPTY)
    general.click()
    expect(radio(modes["light"])).to_be_checked()
    expect(radio(colors["sky"])).to_be_checked()
    check(len(patches) == before, "navigating away saved an appearance draft")

    page.emulate_media(color_scheme="dark")
    radio(modes["system"]).check()
    expect(root).to_have_attribute("data-theme", "dark")
    system = {**_EMPTY, "theme_mode": "system"}
    save(system)
    page.reload()
    expect(radio(modes["system"])).to_be_checked()
    expect(root).to_have_attribute("data-theme", "dark")
    for scheme in ("light", "dark"):
        page.emulate_media(color_scheme=scheme)
        expect(root).to_have_attribute("data-theme", scheme)
        expect(radio(modes["system"])).to_be_checked()
    persisted(system)
    radio(modes["light"]).check()
    save(_EMPTY)
    expect(root).to_have_attribute("data-theme", "light")
    page.emulate_media(color_scheme="light")
    check(patches[before:] == [{"theme_mode": "system"}, {"theme_mode": ""}], "unexpected appearance saves")
    return {"discarded": ["dark", "amber"], "system_after_reload": ["dark", "light", "dark"],
            "restored": True}


BRANDING = "/api/v1/branding"


def branding_doc(response, label):
    check(response.status == 200, f"{label} branding HTTP {response.status}")
    return saved_branding(response.json())


def _box(locator):
    return locator.evaluate("""element => {
        const rect = element.getBoundingClientRect();
        return {left: rect.left, top: rect.top, right: rect.right, bottom: rect.bottom,
                width: rect.width, height: rect.height};
    }""")


def _separated(first, second):
    return (first["right"] <= second["left"] or second["right"] <= first["left"]
            or first["bottom"] <= second["top"] or second["bottom"] <= first["top"])


def exercise_branding_name_keyboard(page, card, branding, common, product_input, title_input,
                                    description_input, save_button, patches, modes):
    """Product-name count, Tab through the three fields, Enter sends no PATCH."""
    item = product_input.locator("..")
    expect(item.get_by_text("0 / 32", exact=True)).to_have_text("0 / 32", timeout=12000)
    card.scroll_into_view_if_needed()
    view = page.viewport_size
    check(view == {"width": 1440, "height": 900}, f"viewport {view}")
    for locator in (product_input, title_input, description_input, save_button):
        expect(locator).to_be_in_viewport(ratio=1)
    product_box, save_box = _box(product_input), _box(save_button)
    check(product_box["width"] > 0 and save_box["width"] > 0, "product name or Save has no box")
    check(_separated(product_box, save_box), "product name overlaps Save")
    upload = card.get_by_role(
        "button", name=re.compile(re.escape(branding["uploadLogo"])))
    upload.focus()
    expect(upload).to_be_focused()
    colors = card.get_by_role("radiogroup", name=branding["themeColor"], exact=True)
    sky = colors.get_by_role("radio", name=branding["themeColors"]["sky"], exact=True)
    turquoise = colors.get_by_role("radio", name=branding["themeColors"]["turquoise"], exact=True)
    before_color = len(patches)
    help_button = card.get_by_role("button", name=common["helpTip"]["label"], exact=True)
    upload.press("Tab")
    expect(help_button).to_have_count(4)
    logo_help = card.get_by_text(branding["logoHint"], exact=True).get_by_role("button")
    expect(logo_help).to_be_focused()
    expect(page.get_by_role("tooltip")).to_have_text(branding["logoHelp"])
    logo_help.press("Tab")
    expect(help_button.nth(1)).to_be_focused()
    help_button.nth(1).press("Tab")
    group = card.get_by_role("radiogroup", name=branding["themeMode"], exact=True)
    light = group.get_by_role("radio", name=modes["light"], exact=True)
    dark = group.get_by_role("radio", name=modes["dark"], exact=True)
    expect(light).to_be_focused()
    light.press("ArrowRight")
    expect(dark).to_be_focused()
    expect(dark).to_be_checked()
    expect(page.locator("html")).to_have_attribute("data-theme", "dark")
    expect(card.get_by_text(branding["previewing"], exact=True)).to_be_visible()
    check(page.evaluate("localStorage.getItem('gpuworks.theme-default')") == "light", "preview cached")
    dark.press("ArrowLeft")
    expect(light).to_be_checked()
    expect(page.locator("html")).to_have_attribute("data-theme", "light")
    expect(card.get_by_text(branding["previewing"], exact=True)).to_have_count(0)
    light.press("Tab")
    expect(help_button.nth(2)).to_be_focused()
    help_button.nth(2).press("Tab")
    expect(sky).to_be_focused()
    expect(sky).to_be_checked()
    sky.press("ArrowRight")
    expect(turquoise).to_be_focused()
    expect(turquoise).to_be_checked()
    expect(page.locator("html")).to_have_attribute("data-theme-color", "turquoise")
    check(page.evaluate("localStorage.getItem('gpuworks.theme-color')") is None, "colour preview cached")
    expect(sky).not_to_be_checked()
    turquoise.press("ArrowLeft")
    expect(sky).to_be_focused()
    expect(sky).to_be_checked()
    expect(turquoise).not_to_be_checked()
    sky.press("Tab")
    expect(title_input).to_be_focused()
    check(len(patches) == before_color, "navigating theme colors saved an unsubmitted draft")
    title_input.press("Tab")
    expect(help_button.nth(3)).to_be_focused()
    expect(page.get_by_role("tooltip")).to_have_text(branding["productNameHelp"])
    help_button.nth(3).press("Tab")
    expect(product_input).to_be_focused()
    product_input.press("Tab")
    expect(description_input).to_be_focused()
    save_button.focus()
    expect(save_button).to_be_focused()
    product_input.focus()
    expect(product_input).to_be_focused()
    before = len(patches)
    submitted = False
    try:
        with page.expect_request(lambda request: urlsplit(request.url).path == BRANDING
                                  and request.method == "PATCH", timeout=1000):
            product_input.press("Enter")
        submitted = True
    except PlaywrightTimeout:
        submitted = False
    check(not submitted, "Enter in the product name submitted branding")
    expect(product_input).to_have_value("")
    check(len(patches) == before, "Enter recorded a branding PATCH")
    return {"count": "0 / 32",
            "tab": ["upload", "logo help", "appearance help", "default appearance", "theme color help", "theme color", "top bar title", "browser title help", "browser and sign-in title", "sign-in text"],
            "save_focused": True, "enter_submitted": False, "viewport": view,
            "overlaps_save": False}


def exercise_description(page, context, description_input, login_description, patches, report):
    # 2.6: paste, keyboard clear, then keyboard editing. The newline in the
    # typed description is what the later save, reload and GET keep.
    context.grant_permissions(["clipboard-read", "clipboard-write"])
    pasted = "粘A1."
    patches_before_edit = len(patches)
    page.evaluate("(text) => navigator.clipboard.writeText(text)", pasted)
    description_input.click()
    description_input.press("Control+V")
    expect(description_input).to_have_value(pasted)
    description_input.press("Control+A")
    description_input.press("Backspace")
    expect(description_input).to_have_value("")
    first_line, second_line = login_description.split("\n", 1)
    description_input.press_sequentially(first_line)
    description_input.press("Enter")
    description_input.press_sequentially(second_line)
    expect(description_input).to_have_value(login_description)
    check(len(patches) == patches_before_edit, "editing the login description submitted branding")
    report["last_step"] = "login-description-edited"
    report["text_edit"] = {"pasted": pasted, "cleared": True, "keyboard": login_description}
