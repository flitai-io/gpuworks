// The server's default side menu, as GET /api/v1/console/manifest sends it.
// The file is written and checked by the server's own test
// (internal/server/api/console_menu_test.go), so a console test that renders
// it renders what the server sends.
import fs from "node:fs";
import type { ConsoleMenu } from "../../src/consoleManifest.ts";

export const defaultConsoleMenu: ConsoleMenu = JSON.parse(
  fs.readFileSync(new URL("../fixtures/consoleMenuDefault.json", import.meta.url), "utf8"),
);

/**
 * viewerConsoleMenus are the default menus of a member of the default tenant
 * and of an administrator of another tenant, as the manifest sends them
 * (written and checked by the same server test), each narrowed by the server
 * to the actions the viewer may take.
 */
export function viewerConsoleMenus(): { member: ConsoleMenu; other_tenant_admin: ConsoleMenu } {
  return JSON.parse(fs.readFileSync(new URL("../fixtures/consoleMenuViewers.json", import.meta.url), "utf8"));
}

/** consoleMenu returns a fresh copy of the default menu, for a test to change. */
export function consoleMenu(): ConsoleMenu {
  return structuredClone(defaultConsoleMenu);
}

/** manifestWithMenu is a community manifest carrying menu (the default one unless given). */
export function manifestWithMenu(menu: ConsoleMenu = consoleMenu()) {
  return { edition: "community", features: [], nav: [], banners: [], menu };
}
