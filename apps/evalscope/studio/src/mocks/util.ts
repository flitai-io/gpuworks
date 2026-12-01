import { HttpResponse } from "msw";
import type { ErrorDetail } from "../api/types";

export const P = "*/api/v1/studio";

export function apiError(
  status: number,
  code: string,
  message: string,
  params: Record<string, unknown> = {},
  details: (Partial<ErrorDetail> & { message: string })[] = [],
) {
  const full: ErrorDetail[] = details.map((d) => ({ path: null, file: null, line: null, ...d }));
  return HttpResponse.json({ error: { code, message, params, details: full } }, { status });
}

export const notFound = (kind: string, id: string) =>
  apiError(404, "studio.not_found", `${kind} ${id} not found`, { kind, id });

/** Write requests must carry X-Studio-Client: 1 (api.md §0.1). Returns an error response or null. */
export function guardWrite(request: Request) {
  if (request.headers.get("X-Studio-Client") !== "1")
    return apiError(403, "studio.client_header_required", "missing X-Studio-Client header");
  const ct = request.headers.get("Content-Type") ?? "";
  if (request.method !== "DELETE" && !ct.includes("application/json") && !ct.includes("multipart/form-data")) {
    // Body-less POSTs (stop/clone/duplicate) are allowed without a content type.
    if (ct) return apiError(415, "studio.unsupported_media_type", "expected application/json");
  }
  return null;
}

export async function body<T>(request: Request): Promise<T> {
  const text = await request.text();
  return (text ? JSON.parse(text) : {}) as T;
}

export function paginate<T>(items: T[], url: URL, defSize = 20, maxSize = 200) {
  const page = Math.max(1, Number(url.searchParams.get("page") ?? 1));
  const page_size = Math.min(maxSize, Math.max(1, Number(url.searchParams.get("page_size") ?? defSize)));
  return { items: items.slice((page - 1) * page_size, page * page_size), page, page_size, total: items.length };
}

export const boolParam = (url: URL, k: string) => ["1", "true"].includes(url.searchParams.get(k) ?? "");

export function revisionConflict(current: unknown) {
  return apiError(409, "studio.revision_conflict", "object was modified", { current });
}
