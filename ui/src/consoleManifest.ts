// Wire types of GET /api/v1/console/manifest (dto/console.go): what the
// console shell shows beyond its own pages. The server decides every value;
// the console only renders it.
import { getJSON } from "./api";
import type { ProductMessage } from "./apiError";

export type FeatureAccess = "full" | "read_only" | "locked" | "hidden";

export interface ConsoleFeature {
  key: string;
  access: FeatureAccess;
  presentation: "promote" | "hidden";
  link?: string;
  message?: ProductMessage;
  // A null max is unlimited.
  limits: { dim: string; max: number | null }[];
}

export interface NavContribution {
  id: string;
  group: string;
  label_key: string;
  icon?: string;
  route: string;
  feature?: string;
}

export interface ConsoleBanner {
  id: string;
  severity: "info" | "warning" | "danger";
  message: ProductMessage;
  link?: string;
  // Present when the viewer may acknowledge the banner; a new key raises it again.
  ack_key?: string;
}

/**
 * ConsolePlatform is a limit on the whole server. All show every page:
 * growth_refused refuses what grows the server (the server decides which
 * requests those are; every page and feature works), read_only refuses
 * changes, locked refuses changes and inference. link is the page that
 * lifts it, present for an administrator only.
 */
export interface ConsolePlatform {
  access: "growth_refused" | "read_only" | "locked";
  link?: string;
  // What the control that opens link says; absent leaves the console's own wording.
  action?: ProductMessage;
  message: ProductMessage;
}

/** MenuText is a name in the console's languages; an empty language falls back (see menuLabel). */
export interface MenuText {
  en: string;
  zh: string;
}

/** MenuTarget is where an item leads: a console page (internal) or an address opened in a new tab (external). */
export interface MenuTarget {
  kind: "internal" | "external" | string;
  path?: string;
  url?: string;
}

export interface ConsoleMenuItem {
  id: string;
  source: "builtin" | "contributed" | "custom" | string;
  label_key?: string;
  label?: MenuText;
  icon: string;
  target: MenuTarget;
  also?: string[];
  locked?: boolean;
}

export interface ConsoleMenuGroup {
  id: string;
  label_key?: string;
  label?: MenuText;
  items: ConsoleMenuItem[];
}

/**
 * ConsoleMenu is the side menu the server resolved for this viewer
 * (dto/console_menu.go): ordered, filtered by role, feature and the viewer's
 * actions, renamed. The console renders it as it is.
 */
export interface ConsoleMenu {
  revision: number;
  /** The console path "/" opens. */
  landing: string;
  groups: ConsoleMenuGroup[];
}

export interface ConsoleManifest {
  edition: string;
  features: ConsoleFeature[];
  nav: NavContribution[];
  banners: ConsoleBanner[];
  /** Absent from a server older than menu management. */
  menu?: ConsoleMenu;
  // Absent while nothing is limited.
  platform?: ConsolePlatform;
  // The core actions ("deployments.create", ...) the viewer may take now,
  // computed by the server (its role ceiling less the action restrictions),
  // for hiding the parts of a page the viewer may not use (through
  // useConsoleActions: the tenants page reads tenants.manage, besides
  // tenants_available). The menu is already narrowed to them on the server.
  actions: string[];
  // Present (true) when this server offers the experience environment.
  experience_available?: boolean;
  // Present (true) when the server offers the viewer the tenants page: they
  // manage tenants and a tenant can be created now or one besides the
  // default exists. Absent hides the menu entry and the page.
  tenants_available?: boolean;
  // Present (true) when the server has the console name the viewer's
  // tenant (the account menu): they are outside the default tenant, or a
  // tenant can be created now, or one besides the default exists.
  tenant_shown?: boolean;
}

// An object rather than bare functions, so tests can replace the request.
export const consoleManifestApi = {
  manifest: (signal?: AbortSignal) => getJSON<ConsoleManifest>("/api/v1/console/manifest", signal),
};
