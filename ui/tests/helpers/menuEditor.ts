// The editable model GET /api/v1/console/menu answers before any
// customization, built from the default menu the server sends (the fixture
// its test pins), with the server's dictionaries.
import type { MenuEditor } from "../../src/consoleMenuApi.ts";
import { consoleMenu } from "./consoleMenu.ts";

export const MENU_ICONS = ["dashboard", "monitor", "scheduling", "analytics", "platforms", "nodes", "gpus", "storage", "networks", "kubernetes", "slurm",
  "models", "inference_templates", "images", "deployments", "batches", "playground", "evaluations", "api_keys", "logs", "settings",
  "link", "document", "globe", "terminal", "history", "notifications", "assistant", "user", "branch"];

export function defaultEditor(revision = 0): MenuEditor {
  const menu = consoleMenu();
  return {
    revision,
    landing: "",
    default_landing: "dashboard",
    roles: ["admin", "user"],
    icons: [...MENU_ICONS],
    limits: { label: 64, url: 2048, custom_groups: 32, custom_items: 128 },
    groups: menu.groups.map((group) => ({
      id: group.id,
      source: "builtin",
      label_key: group.label_key,
      label: { en: "", zh: "" },
      hidden: false,
      items: group.items.map((item) => ({
        id: item.id,
        source: item.source,
        label_key: item.label_key,
        label: { en: "", zh: "" },
        icon: item.icon,
        target: item.target,
        hidden: false,
        roles: ["admin", "user"],
        roles_set: false,
        allowed_roles: ["admin", "user"],
        default_group: group.id,
        ...(item.id === "settings" ? { required: true } : {}),
      })),
    })),
    defaults: menu.groups.map((group) => ({ id: group.id, items: group.items.map((item) => item.id) })),
  };
}
