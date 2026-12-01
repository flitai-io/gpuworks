// Mock side of api.md §2.1 (per-endpoint proxy): settings, masking and the route a request takes.
import type { NodeProxy, ProxyRoute, ProxySetting, ProxySettingInput } from "../../api/types";

const PROXY_URL_RE = /^(https?|socks5h?):\/\/[^\s/?#]+\/?$/i;

/** The node proxy the mock container sees (what the platform injects). */
export const mockNodeProxy: NodeProxy = {
  http: null,
  https: { url: "http://***:***@proxy.corp.example:3128", env_var: "HTTPS_PROXY" },
  all: null,
  no_proxy: "127.0.0.1,localhost,::1",
  no_proxy_env_var: "NO_PROXY",
};

export const defaultProxy: ProxySetting = { mode: "node", url: null, has_credentials: false, no_proxy: "" };

export function maskProxyUrl(url: string): string {
  const m = url.match(/^([a-z0-9]+:\/\/)([^@/]*)@(.*)$/i);
  if (!m) return url;
  return `${m[1]}${m[2].includes(":") ? "***:***" : "***"}@${m[3]}`;
}

/** The stored setting and the full custom URL, or an error message (field `proxy.url`). */
export function applyProxy(
  input: ProxySettingInput | undefined,
  previous: { setting: ProxySetting; url: string | null } | null,
): { setting: ProxySetting; url: string | null } | { error: string } {
  const mode = input?.mode ?? "node";
  const noProxy = (input?.no_proxy ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean)
    .join(",");
  if (mode !== "custom") {
    if (input?.url) return { error: `proxy.mode=${mode} does not take a url` };
    return { setting: { mode, url: null, has_credentials: false, no_proxy: noProxy }, url: null };
  }
  let url = (input?.url ?? "").trim().replace(/\/$/, "");
  if (!url) {
    if (previous?.setting.mode !== "custom" || !previous.url) return { error: "proxy.url is required for mode custom" };
    url = previous.url;
  } else if (!PROXY_URL_RE.test(url)) return { error: "Invalid proxy URL" };
  const creds = url.includes("@");
  return { setting: { mode, url: maskProxyUrl(url), has_credentials: creds, no_proxy: noProxy }, url };
}

/** Where requests to `baseUrl` go under `setting` (custom URL masked). */
export function mockRoute(baseUrl: string, setting: ProxySetting): ProxyRoute {
  const host = baseUrl.replace(/^[a-z]+:\/\//i, "").split(/[/:]/)[0];
  const bypass = (list: string) =>
    list
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean)
      .some((e) => e === "*" || host === e.replace(/^[*.]+/, "") || host.endsWith(`.${e.replace(/^[*.]+/, "")}`));
  if (setting.mode === "direct") return { proxy: null, reason: "direct", env_var: null };
  if (setting.mode === "custom")
    return bypass(setting.no_proxy)
      ? { proxy: null, reason: "no_proxy", env_var: null }
      : { proxy: setting.url, reason: "custom", env_var: null };
  if (bypass(`${mockNodeProxy.no_proxy},${setting.no_proxy}`))
    return { proxy: null, reason: "no_proxy", env_var: null };
  const v = baseUrl.startsWith("https:") ? mockNodeProxy.https : mockNodeProxy.http;
  return v
    ? { proxy: v.url, reason: "node", env_var: v.env_var }
    : { proxy: null, reason: "node_unset", env_var: null };
}
