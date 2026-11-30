export type PluginAdminRoute = { method: string; path: string };

// Static segments use the extapi manifest grammar and exclude dot segments.
const PATH = /^\/(?:[a-z0-9_.-]+(?:\/[a-z0-9_.-]+)*)?$/;

export function matchPluginAdminRoute(
  allowed: PluginAdminRoute[],
  request: { path?: unknown; method?: unknown },
): PluginAdminRoute | 400 | 403 {
  const { path, method } = request;
  if (typeof path !== "string" || typeof method !== "string" || !PATH.test(path) ||
      path.split("/").some((segment) => segment === "." || segment === "..")) {
    return 400;
  }
  return allowed.find((route) => route.path === path && route.method === method) ?? 403;
}
