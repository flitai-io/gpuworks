import "@testing-library/jest-dom/vitest";
import { cleanup, configure } from "@testing-library/react";
import { afterAll, afterEach, beforeAll, beforeEach } from "vitest";
import i18n from "i18next";
import { initI18n } from "../src/i18n";
import { resetDb } from "../src/mocks/db";
import { server } from "./server";

// Full-app renders (lazy routes, antd) are slow on a loaded CI box; the 1 s default is too tight.
configure({ asyncUtilTimeout: 15000 });

// jsdom gaps antd relies on. matchMedia answers like a 1280 px wide, light
// themed desktop browser (antd Grid breakpoints use min-width queries).
const VIEWPORT_WIDTH = 1280;
if (!window.matchMedia) {
  Object.defineProperty(window, "matchMedia", {
    writable: true,
    value: (query: string) => ({
      matches: (() => {
        const min = query.match(/min-width:\s*(\d+)px/);
        const max = query.match(/max-width:\s*(\d+(?:\.\d+)?)px/);
        if (min || max) return (!min || VIEWPORT_WIDTH >= Number(min[1])) && (!max || VIEWPORT_WIDTH <= Number(max[1]));
        return false;
      })(),
      media: query,
      onchange: null,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }),
  });
}
class RO {
  observe() {}
  unobserve() {}
  disconnect() {}
}
(globalThis as unknown as { ResizeObserver: typeof RO }).ResizeObserver ??= RO;
// jsdom resolves the whole antd CSS-in-JS cascade on every getComputedStyle
// call (~300 ms each on a full page, measured): one getByRole with a name took
// ~18 s. Tests run without stylesheets anyway (vitest css: false, and antd's
// class-based styles are not what we assert), so computed style = inline style.
window.getComputedStyle = ((elt: Element) => (elt as HTMLElement).style) as typeof window.getComputedStyle;
window.scrollTo = () => {};
// react-router's data router and our fetch calls hand jsdom's AbortSignal to
// undici's Request, which rejects it; drop the signal in tests (nothing here
// depends on aborting a request).
const NodeRequest = globalThis.Request;
globalThis.Request = class extends NodeRequest {
  constructor(input: RequestInfo | URL, init?: RequestInit) {
    if (init?.signal) {
      const { signal: _signal, ...rest } = init;
      super(input, rest);
    } else {
      super(input, init);
    }
  }
} as typeof Request;
Element.prototype.scrollIntoView ??= () => {};

beforeAll(() => {
  server.listen({ onUnhandledRequest: "error" });
});

beforeEach(async () => {
  resetDb();
  try {
    window.localStorage.clear();
  } catch {
    /* ignore */
  }
  initI18n("zh");
  await i18n.changeLanguage("zh");
});

afterEach(() => {
  cleanup();
  server.resetHandlers();
  server.events.removeAllListeners();
});

afterAll(() => server.close());
