import type { Endpoint, ProxyMode, ProxySettingInput } from "../../api/types";

/** The proxy part of the endpoint form (api.md §2.1). `url` is only what the user typed. */
export type ProxyFormValues = { mode: ProxyMode; url?: string; no_proxy?: string };

export const PROXY_MODES: ProxyMode[] = ["node", "custom", "direct"];

/** http(s) or socks5(h), optional credentials, host[:port], nothing after an optional "/". */
export const PROXY_URL_RE = /^(https?|socks5h?):\/\/[^\s/?#]+\/?$/i;

export function initialProxy(ep?: Endpoint | null): ProxyFormValues {
  return { mode: ep?.proxy?.mode ?? "node", url: "", no_proxy: ep?.proxy?.no_proxy ?? "" };
}

/**
 * Wire `proxy`: always sent (a PUT without it would reset the endpoint to "node"). In custom mode a typed
 * URL replaces the stored one; no URL keeps it (with its credentials, which never reach the browser).
 */
export function toProxyInput(v: ProxyFormValues | undefined): ProxySettingInput {
  const mode = v?.mode ?? "node";
  const out: ProxySettingInput = { mode, no_proxy: mode === "direct" ? "" : (v?.no_proxy ?? "").trim() };
  const url = (v?.url ?? "").trim();
  if (mode === "custom" && url) out.url = url;
  return out;
}
