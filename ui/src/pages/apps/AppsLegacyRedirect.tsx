import { Navigate, useLocation } from "react-router-dom";

/**
 * Where an address of the earlier single apps page now lives. That page kept
 * its tab, app filter, open app, open instance and open run in the query;
 * each maps onto the page that holds it now.
 */
export function legacyAppsTarget(search: string): string {
  const params = new URLSearchParams(search);
  const instance = params.get("instance");
  const run = params.get("run");
  const detail = params.get("detail");
  const app = params.get("app");
  if (run) return `/tasks/job-runs/${encodeURIComponent(run)}`;
  if (instance) {
    const view = params.get("view");
    const tab = view === "jobs" || view === "logs" ? view : null;
    return `/apps/instances/${encodeURIComponent(instance)}${tab ? `?tab=${tab}` : ""}`;
  }
  if (params.get("tab") === "instances") return app ? `/apps/instances?${new URLSearchParams({ app })}` : "/apps/instances";
  if (detail) return `/apps/catalog?${new URLSearchParams({ detail })}`;
  return "/apps/catalog";
}

/** The older /apps address, sent on to the page that now shows what it asked for. */
export default function AppsLegacyRedirect() {
  const { search } = useLocation();
  return <Navigate to={legacyAppsTarget(search)} replace />;
}
