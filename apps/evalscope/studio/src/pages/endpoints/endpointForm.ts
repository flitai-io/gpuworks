import type { Endpoint, EndpointInput, KeyMode } from "../../api/types";
import { initialProxy, toProxyInput, type ProxyFormValues } from "./proxyForm";

export type HeaderRow = { name?: string; value?: string };

export type EndpointFormValues = {
  name: string;
  base_url: string;
  key_mode: KeyMode;
  api_key?: string;
  headers: HeaderRow[];
  timeout: number;
  proxy: ProxyFormValues;
};

export const DEFAULT_TIMEOUT = 60;
export const BASE_URL_RE = /^https?:\/\/\S+$/i;

export const isForbiddenHeader = (name: string | undefined) => (name ?? "").trim().toLowerCase() === "authorization";

export function initialValues(ep?: Endpoint | null): EndpointFormValues {
  return {
    name: ep?.name ?? "",
    base_url: ep?.base_url ?? "",
    key_mode: ep?.key_mode ?? "saved",
    api_key: "",
    headers: Object.entries(ep?.headers ?? {}).map(([name, value]) => ({ name, value })),
    timeout: ep?.timeout ?? DEFAULT_TIMEOUT,
    proxy: initialProxy(ep),
  };
}

/**
 * Wire body for create/update/test. `api_key` is only sent when the user typed one
 * (new endpoint, or "replace" on a saved one) and the mode is `saved`; an unchanged
 * saved key is expressed by omitting the field (api.md §2).
 */
export function toInput(v: EndpointFormValues, sendKey: boolean): EndpointInput {
  const headers: Record<string, string> = {};
  for (const h of v.headers ?? []) {
    const name = (h.name ?? "").trim();
    if (name) headers[name] = h.value ?? "";
  }
  const input: EndpointInput = {
    name: (v.name ?? "").trim(),
    base_url: (v.base_url ?? "").trim(),
    key_mode: v.key_mode,
    headers,
    timeout: Number(v.timeout),
    proxy: toProxyInput(v.proxy),
  };
  if (sendKey && v.key_mode === "saved" && v.api_key) input.api_key = v.api_key;
  return input;
}

export const maskKey = (last4: string | null | undefined) => `••••${last4 ?? ""}`;
