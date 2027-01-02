import type { ColorPreference } from "../theme/colorMode";

// ServerListen is the control plane's listen configuration (server.yaml).
// Agent and gateway are empty when they inherit the console addresses.
export interface ServerListen {
  console: string[];
  agent: string[];
  gateway: string[];
  running: { addr: string; functions: string[] }[];
  restart_pending: boolean;
  config_path: string;
  editable: boolean;
  overridden: boolean;
  per_member?: boolean;
  restart_mode: "self" | "command";
  restart_command?: string;
}

// SecuritySettings are the platform-wide security switches; only an
// administrator can change them.
/**
 * Branding is how the console presents itself. An empty field means the
 * built-in default, rendered in the viewer's language.
 */
export interface Branding {
  product_name: string;
  console_title: string;
  login_description: string;
  /** Base64 data: URL (PNG, JPEG, WebP or SVG), or "" for the built-in mark. */
  logo: string;
  /** Optional dark artwork. Empty uses the original logo in both modes. */
  logo_dark: string;
  /** One of theme_colors, or "" for the default. */
  theme_color: string;
  /** Platform default for browsers without a personal preference. */
  theme_mode: "" | "dark" | "system";
}

/** Read-only choices from GET /branding/options, the default first. */
export interface BrandingOptions {
  theme_colors: string[];
  theme_modes: ColorPreference[];
}

export interface SecuritySettings {
  /** Lets the playground HTML preview make network requests; off by default. */
  playground_preview_network: boolean;
  /**
   * Accepts /v1 requests that present no API key, anonymously; off by default.
   * A request that does present a key is still verified either way.
   */
  inference_open_access: boolean;
  /**
   * Lets a deployment's own docker args and mounts take host access (ADR
   * 0129); off by default. The server judges which options that covers.
   */
  container_host_access: boolean;
  /** Read-only server.yaml ceiling: when false, container_host_access cannot be enabled via the console. */
  allow_container_host_access?: boolean;
  /** Read-only server.yaml ceiling for Web Terminal targets ("host", "container", or "off"). */
  webterm_max_mode?: "off" | "container" | "host";
  /** Read-only server.yaml policy for console upgrades ("signed_only", "off", or "all"). */
  console_upgrade?: "off" | "signed_only" | "all";
  /** Platform step-up authentication requirement for high-risk actions. */
  high_risk_action_verification_mode?: "off" | "password" | "totp" | "password_and_totp";
  /** Values high_risk_action_verification_mode may take under the floor in server.yaml. */
  high_risk_action_verification_modes?: string[];
  /** Live command risk guard mode in Web Terminals (defaults to enforce). */
  webterm_guard_mode?: "enforce" | "observe" | "off";
  /** Values webterm_guard_mode may take under the floor in server.yaml. */
  webterm_guard_modes?: string[];
  /** Verification method when command guard holds a risky command (defaults to auto). */
  webterm_guard_auth_mode?: "auto" | "password" | "totp" | "password_and_totp";
  /** Values webterm_guard_auth_mode may take under the verification floor in server.yaml. */
  webterm_guard_auth_modes?: string[];
  /** Requires accounts holding high-sensitivity permissions (nodes.terminal, nodes.access) to enable MFA. */
  require_mfa_for_privileged?: boolean;
}

export interface ServerListenUpdate {
  console: string[];
  agent: string[];
  gateway: string[];
}

export interface AccessAddressCheckItem {
  id: string;
  status: "pass" | "warn" | "fail" | "skip" | "na";
  code?: string;
  params?: Record<string, unknown>;
  message?: string;
}

export interface AccessAddressCheck {
  ok: boolean;
  url: string;
  checked_at: string;
  holder?: string;
  items: AccessAddressCheckItem[];
}

export interface AccessAddressNodeSample {
  node_uuid: string;
  node_name: string;
  code?: string;
  reason?: string;
  reverts?: number;
}

export interface AccessAddressConvergenceBucket {
  state: string;
  count: number;
  samples: AccessAddressNodeSample[];
}

export interface AccessAddressConvergence {
  known: number;
  total: number;
  buckets: AccessAddressConvergenceBucket[];
}

export interface AccessAddressEntry {
  kind: "kubernetes" | "slurm";
  uuid: string;
  name: string;
  server_url: string;
  managed: boolean;
  needs_apply: boolean;
  status: string;
  code?: string;
  failed_nodes?: string[];
  command?: string;
}

export interface AccessAddressStatus {
  url: string;
  check?: AccessAddressCheck;
  holder?: string;
  pin_count: number;
  pins_last_changed_at?: string;
  convergence: AccessAddressConvergence;
  entries: AccessAddressEntry[];
}

export interface AccessAddressSaveResponse {
  url: string;
  check: AccessAddressCheck;
  holder?: string;
  pin_count: number;
  pins_last_changed_at?: string;
  https_nodes_staying: number;
  https_entries_staying: number;
  manual_kube_entries?: AccessAddressEntry[];
  manual_slurm_entries?: AccessAddressEntry[];
}

export interface AccessAddressRetryRequest {
  node_uuids?: string[];
  filter?: "reverted";
  expected_total?: number;
}

export interface AccessAddressRetryItem {
  node_uuid: string;
  ok: boolean;
  code?: string;
  params?: Record<string, unknown>;
  message?: string;
}

export interface AccessAddressRetryResponse {
  items: AccessAddressRetryItem[];
  total: number;
  succeeded: number;
  failed: number;
}

// unreadableSetting reports a GET /settings entry the server could not read:
// in place of the value it lists {"error": {"code": "SETTING_JSON_INVALID", ...}}.
// A form starts from its defaults instead, and saving replaces the value.
export function unreadableSetting(value: unknown): boolean {
  if (!value || typeof value !== "object") return false;
  const error = (value as { error?: { code?: unknown } }).error;
  return typeof error === "object" && error !== null && error.code === "SETTING_JSON_INVALID";
}
