import { withBase } from "../basePath";
import type { ErrorDetail } from "./types";

export const API_PREFIX = "/api/v1/studio";

export class StudioApiError extends Error {
  code: string;
  status: number;
  params: Record<string, unknown>;
  details: ErrorDetail[];

  constructor(init: {
    code: string;
    status: number;
    message: string;
    params?: Record<string, unknown>;
    details?: ErrorDetail[];
  }) {
    super(init.message);
    this.name = "StudioApiError";
    this.code = init.code;
    this.status = init.status;
    this.params = init.params ?? {};
    this.details = init.details ?? [];
  }
}

export type Method = "GET" | "POST" | "PUT" | "DELETE";

type QueryValue = string | number | boolean | null | undefined | string[];

export function buildQuery(params?: Record<string, QueryValue>): string {
  if (!params) return "";
  const sp = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === "") continue;
    if (Array.isArray(value)) {
      if (value.length) sp.set(key, value.join(","));
    } else if (typeof value === "boolean") {
      sp.set(key, value ? "1" : "0");
    } else {
      sp.set(key, String(value));
    }
  }
  const s = sp.toString();
  return s ? `?${s}` : "";
}

async function parseError(res: Response): Promise<StudioApiError> {
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    return new StudioApiError({ code: "studio.bad_response", status: res.status, message: `HTTP ${res.status}` });
  }
  const err = (body as { error?: unknown })?.error;
  if (err && typeof err === "object" && typeof (err as { code?: unknown }).code === "string") {
    const e = err as { code: string; message?: string; params?: Record<string, unknown>; details?: ErrorDetail[] };
    return new StudioApiError({
      code: e.code,
      status: res.status,
      message: e.message ?? e.code,
      params: e.params,
      details: e.details,
    });
  }
  // Patch (non-studio) endpoints answer {"error": "text", "errors": [...]}.
  if (typeof err === "string") {
    const rowErrors = (body as { errors?: ErrorDetail[] }).errors;
    return new StudioApiError({
      code: "studio.legacy_error",
      status: res.status,
      message: err,
      params: { message: err },
      details: Array.isArray(rowErrors) ? rowErrors : [],
    });
  }
  return new StudioApiError({ code: "studio.bad_response", status: res.status, message: `HTTP ${res.status}` });
}

/** Low-level request against an app-absolute path (studio API or patch API), below the app's base path. */
export async function rawRequest<T>(
  method: Method,
  url: string,
  body?: unknown,
  init?: { signal?: AbortSignal },
): Promise<T> {
  const headers: Record<string, string> = {};
  let payload: BodyInit | undefined;
  if (method !== "GET") headers["X-Studio-Client"] = "1";
  if (body instanceof FormData) {
    payload = body;
  } else if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    payload = JSON.stringify(body);
  }
  let res: Response;
  try {
    // Absolute URL so Node's fetch (tests) resolves it the same way a browser does.
    const based = withBase(url);
    const abs = typeof window !== "undefined" ? new URL(based, window.location.href).toString() : based;
    res = await fetch(abs, { method, headers, body: payload, signal: init?.signal, credentials: "same-origin" });
  } catch (e) {
    if ((e as Error)?.name === "AbortError") throw e;
    throw new StudioApiError({ code: "studio.network", status: 0, message: (e as Error)?.message ?? "network error" });
  }
  if (!res.ok) throw await parseError(res);
  if (res.status === 204) return undefined as T;
  try {
    return (await res.json()) as T;
  } catch {
    throw new StudioApiError({ code: "studio.bad_response", status: res.status, message: "invalid JSON" });
  }
}

export function request<T>(method: Method, path: string, body?: unknown, init?: { signal?: AbortSignal }): Promise<T> {
  return rawRequest<T>(method, `${API_PREFIX}${path}`, body, init);
}

/** A studio API URL for links and downloads (below the base path). */
export const studioUrl = (path: string) => withBase(`${API_PREFIX}${path}`);

/**
 * multipart upload with progress (XMLHttpRequest, fetch has no upload progress).
 * `extra` fields are appended after the files.
 */
export function uploadFiles<T>(
  url: string,
  files: File[],
  onProgress?: (percent: number) => void,
  extra?: Record<string, string>,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const form = new FormData();
    for (const f of files) form.append("file", f, f.name);
    for (const [k, v] of Object.entries(extra ?? {})) form.append(k, v);
    const xhr = new XMLHttpRequest();
    xhr.open("POST", withBase(url));
    xhr.setRequestHeader("X-Studio-Client", "1");
    xhr.withCredentials = true;
    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable && onProgress) onProgress(Math.round((ev.loaded / ev.total) * 100));
    };
    xhr.onerror = () => reject(new StudioApiError({ code: "studio.network", status: 0, message: "network error" }));
    xhr.onload = () => {
      const res = new Response(xhr.responseText || null, { status: xhr.status });
      if (xhr.status >= 200 && xhr.status < 300) {
        try {
          resolve(JSON.parse(xhr.responseText) as T);
        } catch {
          reject(new StudioApiError({ code: "studio.bad_response", status: xhr.status, message: "invalid JSON" }));
        }
      } else {
        parseError(res).then(reject, reject);
      }
    };
    xhr.send(form);
  });
}
