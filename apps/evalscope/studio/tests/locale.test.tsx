import { screen, waitFor } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import i18n from "i18next";
import { initI18n } from "../src/i18n";
import { LOCALE_CHOSEN_KEY, LOCALE_KEY, pickLocale, resolveInitialLocale } from "../src/utils/locale";
import { renderRoute } from "./utils";

describe("locale resolution (ui-pages §4)", () => {
  it("?lang= wins on first load and is remembered", () => {
    expect(resolveInitialLocale("?lang=en", "zh-CN")).toBe("en");
    expect(localStorage.getItem(LOCALE_KEY)).toBe("en");
    // later loads without ?lang keep it
    expect(resolveInitialLocale("", "zh-CN")).toBe("en");
  });

  it("a language the user picked beats ?lang=", () => {
    localStorage.setItem(LOCALE_KEY, "zh");
    localStorage.setItem(LOCALE_CHOSEN_KEY, "1");
    expect(resolveInitialLocale("?lang=en", "en-US")).toBe("zh");
  });

  it("falls back to the browser language, then Chinese", () => {
    expect(resolveInitialLocale("", "en-GB")).toBe("en");
    expect(resolveInitialLocale("", "fr-FR")).toBe("zh");
    expect(resolveInitialLocale("?lang=xx", "")).toBe("zh");
  });

  it("survives a storage that throws", () => {
    const get = Storage.prototype.getItem;
    const set = Storage.prototype.setItem;
    Storage.prototype.getItem = () => {
      throw new Error("blocked");
    };
    Storage.prototype.setItem = () => {
      throw new Error("blocked");
    };
    try {
      expect(resolveInitialLocale("?lang=en", "zh")).toBe("en");
    } finally {
      Storage.prototype.getItem = get;
      Storage.prototype.setItem = set;
    }
  });

  it("pickLocale falls back to the other language", () => {
    expect(pickLocale({ zh: "快速体检", en: "Quick check-up" }, "en")).toBe("Quick check-up");
    expect(pickLocale({ zh: "", en: "Only English" }, "zh")).toBe("Only English");
    expect(pickLocale("plain", "en")).toBe("plain");
    expect(pickLocale(null, "en")).toBe("");
  });
});

describe("language in the app", () => {
  it("renders English everywhere, including status labels and errors", async () => {
    initI18n("en");
    await i18n.changeLanguage("en");
    renderRoute("/tasks");
    expect(await screen.findByText("All 7")).toBeInTheDocument();
    expect(screen.getAllByText("Running").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Interrupted").length).toBeGreaterThan(0);
    expect(screen.getByRole("link", { name: /Switch to classic UI/ })).toHaveAttribute("href", "/dashboard?lang=en");
  });

  it("the header switch changes language and marks it as the user's choice", async () => {
    const { user } = renderRoute("/tasks");
    await screen.findByText("全部 7");
    await user.click(screen.getByText("EN"));
    expect(await screen.findByText("All 7")).toBeInTheDocument();
    expect(localStorage.getItem(LOCALE_KEY)).toBe("en");
    expect(localStorage.getItem(LOCALE_CHOSEN_KEY)).toBe("1");
    await waitFor(() => expect(document.documentElement.lang).toBe("en"));
  });
});
