"""Exercise the branding card's two images with independent SVG bytes."""
import base64
import re
from urllib.parse import urlsplit

from playwright.sync_api import expect
from platform_token_read_revoke import button, check
from settings_branding_inventory import BRANDING, branding_doc


def _svg(fill):
    return (f'<svg xmlns="http://www.w3.org/2000/svg" width="32" height="32">'
            f'<rect x="8" y="8" width="16" height="16" fill="{fill}"/></svg>').encode()


def _logo_url(raw):
    return "data:image/svg+xml;base64," + base64.b64encode(raw).decode()


def exercise_branding_single_field(page, card, branding, field_input, click_save, server_base):
    """Change one stored branding field at a time, then return the card to empty."""
    name_a, name_b, description = "AlphaName", "BetaName", "Sign-in line"
    empty = {"product_name": "", "console_title": "", "login_description": "", "logo": "", "logo_dark": "", "theme_color": "", "theme_mode": ""}
    expect(card.get_by_role("switch")).to_have_count(0, timeout=12000)
    expect(card.locator("input[type=file]")).to_have_count(1, timeout=12000)
    name = field_input(branding["productName"])
    title = field_input(branding["consoleTitle"])
    sign_in = field_input(branding["loginDescription"], "textarea")

    previous = empty

    def save_exact(body, label):
        nonlocal previous
        with page.expect_response(lambda response: urlsplit(response.url).path == BRANDING
                                  and response.request.method == "PATCH") as saved:
            click_save()
        check(saved.value.status == 200, f"{label} HTTP {saved.value.status}")
        sent = saved.value.request.post_data_json
        check(sent == {key: value for key, value in body.items() if value != previous[key]}, f"{label} body differs")
        stored = branding_doc(page.request.get(server_base + BRANDING), label)
        check(stored == body, f"{label} independent GET differs")
        previous = stored
        return stored

    name.fill(name_a)
    save_exact({**empty, "product_name": name_a}, "product name A")
    expect(title).to_have_value("")
    expect(sign_in).to_have_value("")
    name.fill(name_b)
    save_exact({**empty, "product_name": name_b}, "product name B")
    expect(title).to_have_value("")
    expect(sign_in).to_have_value("")
    sign_in.fill(description)
    save_exact({**empty, "product_name": name_b, "login_description": description},
               "sign-in text set")
    expect(name).to_have_value(name_b)
    expect(title).to_have_value("")
    sign_in.fill("")
    save_exact({**empty, "product_name": name_b}, "sign-in text cleared")
    expect(title).to_have_value("")

    logo_a, logo_b = _svg("#112233"), _svg("#445566")
    url_a, url_b = _logo_url(logo_a), _logo_url(logo_b)
    accept_logo(page, card, branding, logo_a, "uploadLogo")
    expect_pair(card, branding, url_a, url_a)
    save_exact({**empty, "product_name": name_b, "logo": url_a}, "logo A")
    expect(name).to_have_value(name_b)
    expect(title).to_have_value("")
    expect(sign_in).to_have_value("")
    accept_logo(page, card, branding, _svg("#ffffff"), "uploadDarkLogo", "dark")
    expect_pair(card, branding, url_a, _logo_url(_svg("#ffffff")))
    accept_logo(page, card, branding, logo_b, "replaceLogo")
    expect_pair(card, branding, url_b, url_b)
    save_exact({**empty, "product_name": name_b, "logo": url_b}, "logo B")
    expect(name).to_have_value(name_b)
    expect(title).to_have_value("")
    expect(sign_in).to_have_value("")
    button(card, branding["restoreDefault"]).click()
    # BrandMark always renders an <img> and falls back to the built-in wordmark,
    # so "restored" is the fallback src rather than a missing element.
    expect(card.locator("img.app-brand-logo")).to_have_attribute(
        "src", "/assets/gpuworks-wordmark.svg")
    save_exact({**empty, "product_name": name_b}, "logo cleared")
    expect(title).to_have_value("")
    expect(sign_in).to_have_value("")
    name.fill("")
    save_exact(empty, "single-field restore")
    return {"switches": 0, "upload_selects": 1, "name_a": name_a, "name_b": name_b,
            "description_cleared": True, "logo_replaced": True, "logo_cleared": True}


_SURFACES = {"light": "rgb(245, 247, 250)", "dark": "rgb(23, 26, 31)"}


def accept_logo(page, card, branding, raw, action, mode="light"):
    if action == "replaceLogo":
        key = "replaceDarkLogo" if mode == "dark" else "replaceLightLogo"
        trigger = card.get_by_role("button", name=branding[key], exact=True)
        expect(trigger).to_have_text(branding[action])
        with page.expect_file_chooser() as chooser:
            trigger.press("Enter")
    else:
        with page.expect_file_chooser() as chooser:
            card.get_by_role("button", name=re.compile(re.escape(branding[action]))).click()
    chooser.value.set_files({"name": "logo.svg", "mimeType": "image/svg+xml", "buffer": raw})
    crop = page.get_by_role("dialog").last
    expect(crop.get_by_text(branding["crop"]["title"], exact=True)).to_be_visible()
    expect(crop.locator(".logo-crop-image")).to_be_visible()
    expect(crop.get_by_test_id("logo-crop-preview").locator("span")).to_be_visible()
    for region in (crop.locator(".logo-crop-stage"), crop.get_by_test_id("logo-crop-preview")):
        expect(region).to_have_attribute("data-logo-mode", mode)
        expect(region).to_have_css("background-color", _SURFACES[mode])
    confirm = button(crop, branding["crop"]["confirm"])
    expect(confirm).to_be_enabled(timeout=15000)
    confirm.click()
    expect(crop).to_be_hidden()


def expect_pair(card, branding, logo, logo_dark):
    for mode, label, src in (("light", "logoLight", logo), ("dark", "logoDark", logo_dark)):
        group = card.get_by_role("group", name=branding[label], exact=True)
        surface = group.locator(".branding-logo-preview")
        expect(surface).to_have_attribute("data-logo-mode", mode)
        expect(surface).to_have_css("background-color", _SURFACES[mode])
        image = surface.locator("img.app-brand-logo.is-custom")
        expect(image).to_have_attribute("src", src)
        expect(image).to_be_visible()


def _check_dark_pixels(page, image):
    """Sample the composited image and its immediate surroundings in CSS pixels."""
    expect(image).to_be_visible()
    image.evaluate("el => el.decode()")
    box = image.bounding_box()
    clip = {**box, "x": box["x"] - 4, "width": box["width"] + 4}
    png = page.screenshot(clip=clip, scale="css")
    surrounding, edge, center = page.evaluate("""async data => {
        const img = new Image();
        img.src = 'data:image/png;base64,' + data;
        await img.decode();
        const ctx = document.createElement('canvas').getContext('2d');
        ctx.drawImage(img, 0, 0);
        const rgb = x => [...ctx.getImageData(x, img.height / 2, 1, 1).data].slice(0, 3);
        return [rgb(1), rgb(7), rgb(4 + (img.width - 4) / 2)];
    }""", base64.b64encode(png).decode())
    check(edge == surrounding == [23, 26, 31], f"dark logo backing differs: {edge} vs {surrounding}")
    check(center == [64, 192, 240], f"dark logo was recolored: {center}")


def exercise_logo_draft(page, card, settings, modes, menu, general, patches, base, stored):
    branding = settings["branding"]
    before = len(patches)
    light, dark = _svg("#0076f7"), _svg("#40c0f0")
    logo, logo_dark = _logo_url(light), _logo_url(dark)
    header = page.locator(".app-brand img.app-brand-logo")
    topbar = page.locator(".app-header")
    expect(topbar).to_have_css("background-color", _SURFACES["light"])
    accept_logo(page, card, branding, light, "uploadLogo")
    expect_pair(card, branding, logo, logo)
    expect(button(card, branding["restoreDefault"])).to_be_visible()
    expect(header).to_have_attribute("src", logo)
    card.get_by_role("radio", name=modes["dark"], exact=True).check()
    expect(page.locator("html")).to_have_attribute("data-theme", "dark")
    expect(header).to_have_attribute("src", logo)
    expect(topbar).to_have_css("background-color", _SURFACES["dark"])
    accept_logo(page, card, branding, dark, "uploadDarkLogo", "dark")
    expect_pair(card, branding, logo, logo_dark)
    expect(header).to_have_attribute("src", logo_dark)
    _check_dark_pixels(page, header)
    replacement = _svg("#ffaa00")
    accept_logo(page, card, branding, replacement, "replaceLogo", "dark")
    expect_pair(card, branding, logo, _logo_url(replacement))
    expect(header).to_have_attribute("src", _logo_url(replacement))
    button(card, branding["removeLogo"]).click()
    expect_pair(card, branding, logo, logo)
    expect(header).to_have_attribute("src", logo)
    accept_logo(page, card, branding, dark, "uploadDarkLogo", "dark")
    expect(header).to_have_attribute("src", logo_dark)
    expect(page.locator('link[rel~="icon"]')).to_have_attribute("href", "/favicon.ico")
    menu.get_by_role("link", name=settings["page"]["tabs"]["access"], exact=True).click()
    expect(card).to_have_count(0)
    expect(header).to_have_attribute("src", "/assets/gpuworks-wordmark.svg")
    general.click()
    expect(card.get_by_role("radio", name=modes["light"], exact=True)).to_be_checked()
    expect(card.locator(".branding-logo-pair")).to_have_count(0)
    check(branding_doc(page.request.get(base + BRANDING), "after leaving") == stored,
          "leaving the settings card persisted a logo draft")
    accept_logo(page, card, branding, light, "uploadLogo")
    accept_logo(page, card, branding, dark, "uploadDarkLogo", "dark")
    expect_pair(card, branding, logo, logo_dark)
    expect(header).to_have_attribute("src", logo)
    check(len(patches) == before, "editing the logos submitted a draft")
    return logo, logo_dark


def check_public_logo(page, modes, logo, logo_dark):
    image = page.locator(".auth-brand-panel img.app-brand-logo")
    for mode, url in (("dark", logo_dark), ("light", logo)):
        if mode == "light":
            button(page, modes["switch"]).click()
            page.get_by_role("menuitemradio", name=modes["light"], exact=True).click()
        expect(page.locator("html")).to_have_attribute("data-theme", mode)
        expect(image).to_have_attribute("src", url)
        expect(image).to_be_visible()
        expect(image).to_have_js_property("complete", True)
        expect(image).to_have_js_property("naturalWidth", 32)
        expect(image).to_have_js_property("naturalHeight", 32)
        if mode == "dark":
            _check_dark_pixels(page, image)
        expect(page.locator('link[rel~="icon"]')).to_have_attribute("href", logo)
