import { ConsoleIcon } from "../../ui-kit/consoleIcons";

type Icon = (typeof ConsoleIcon)[keyof typeof ConsoleIcon];

/**
 * MENU_ICONS draws each icon name of the menu's icon set, which the server
 * owns (internal/server/menu/icons.go, which a Go test keeps equal to this
 * table). The server sends names; the console only draws them.
 */
export const MENU_ICONS: Record<string, Icon> = {
  dashboard: ConsoleIcon.dashboard,
  monitor: ConsoleIcon.monitor,
  scheduling: ConsoleIcon.scheduling,
  analytics: ConsoleIcon.analytics,
  tasks: ConsoleIcon.tasks,
  platforms: ConsoleIcon.platforms,
  nodes: ConsoleIcon.nodes,
  gpus: ConsoleIcon.gpus,
  storage: ConsoleIcon.storage,
  networks: ConsoleIcon.networks,
  kubernetes: ConsoleIcon.kubernetes,
  slurm: ConsoleIcon.slurm,
  models: ConsoleIcon.models,
  inference_templates: ConsoleIcon.inferenceTemplates,
  images: ConsoleIcon.images,
  deployments: ConsoleIcon.deployments,
  batches: ConsoleIcon.batches,
  playground: ConsoleIcon.playground,
  evaluations: ConsoleIcon.evaluations,
  apps: ConsoleIcon.apps,
  app_instances: ConsoleIcon.appInstances,
  api_keys: ConsoleIcon.apiKeys,
  logs: ConsoleIcon.logs,
  settings: ConsoleIcon.settings,
  tenants: ConsoleIcon.tenants,
  link: ConsoleIcon.external,
  document: ConsoleIcon.manifest,
  globe: ConsoleIcon.language,
  terminal: ConsoleIcon.terminal,
  history: ConsoleIcon.history,
  notifications: ConsoleIcon.notifications,
  assistant: ConsoleIcon.assistant,
  user: ConsoleIcon.account,
  branch: ConsoleIcon.decision,
};

/** menuIcon is the icon a name draws; a name this console does not know draws the document icon. */
export function menuIcon(name: string | undefined): Icon {
  return (name && MENU_ICONS[name]) || ConsoleIcon.manifest;
}
