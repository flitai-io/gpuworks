// Wire types and calls of menu management (dto/console_menu.go): the
// editable model administrators read, preview, save and reset. Every rule
// (what may be hidden, who may see what, which targets are valid) is the
// server's; the editor only shapes a proposal and shows the answer.
import { getJSON, sendJSON } from "./api/http";
import type { ConsoleMenu, MenuTarget, MenuText } from "./consoleManifest";

export interface MenuEditorItem {
  id: string;
  source: "builtin" | "contributed" | "custom" | string;
  label_key?: string;
  label: MenuText;
  icon: string;
  target: MenuTarget;
  hidden: boolean;
  roles: string[];
  roles_set: boolean;
  allowed_roles: string[];
  default_group?: string;
  required?: boolean;
}

export interface MenuEditorGroup {
  id: string;
  source: "builtin" | "custom" | string;
  label_key?: string;
  label: MenuText;
  hidden: boolean;
  items: MenuEditorItem[];
}

export interface MenuEditor {
  revision: number;
  updated_by?: string;
  updated_at?: string;
  landing: string;
  default_landing: string;
  roles: string[];
  icons: string[];
  groups: MenuEditorGroup[];
  defaults: { id: string; items: string[] }[];
  limits: { label: number; url: number; custom_groups: number; custom_items: number };
}

export interface MenuGroupChange {
  id: string;
  custom?: boolean;
  position?: number;
  hidden?: boolean;
  label: MenuText;
}

export interface MenuItemChange {
  id: string;
  custom?: boolean;
  group?: string;
  position?: number;
  hidden?: boolean;
  label: MenuText;
  roles?: string[];
  icon?: string;
  target?: MenuTarget;
}

export interface MenuSave {
  revision: number;
  landing: string;
  groups: MenuGroupChange[];
  items: MenuItemChange[];
}

export interface MenuPreview {
  roles: { role: string; menu: ConsoleMenu }[];
}

// An object rather than bare functions, so tests can replace the requests.
export const consoleMenuApi = {
  editor: (signal?: AbortSignal) => getJSON<MenuEditor>("/api/v1/console/menu", signal),
  save: (body: MenuSave) => sendJSON<MenuEditor>("PUT", "/api/v1/console/menu", body),
  preview: (body: MenuSave, signal?: AbortSignal) => sendJSON<MenuPreview>("POST", "/api/v1/console/menu/preview", body, signal),
  reset: (revision: number) => sendJSON<MenuEditor>("POST", "/api/v1/console/menu/reset", { revision }),
};
