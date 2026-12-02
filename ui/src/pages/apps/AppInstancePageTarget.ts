import { useEffect, useState } from "react";
import { openAppPage, type AppPageOpen } from "../../appOpenApi";
import type { AppWebView } from "../../appsApi";

/** Where in the app the frame opens: a path below the entry and the query the server checked for it. */
export interface ViewTarget {
  path?: string;
  query?: string;
  /** The declared page's own title, when the page was resolved by the server. */
  page?: AppPageOpen;
}

/**
 * useViewTarget resolves what the address asks the app page to show. A view
 * of the app (its key as ?page=) is known here; a declared page, or
 * parameters for the page (the rest of the address), are checked by the
 * server, which answers where to open it or why it refuses (the error, to be
 * shown). Nothing is asked of the server while the address names neither.
 */
export function useViewTarget({ name, page, extra, views, enabled }: {
  name: string;
  page: string;
  /** The rest of the address (the page's parameters), "" when none. */
  extra: string;
  views: AppWebView[];
  enabled: boolean;
}) {
  const asked = enabled && ((page !== "" && !views.some((view) => view.key === page)) || extra !== "");
  const [state, setState] = useState<{ key: string; target?: ViewTarget; error?: unknown }>();
  const [attempt, setAttempt] = useState(0);
  const key = `${name}\n${page}\n${extra}\n${attempt}`;

  useEffect(() => {
    if (!asked) return;
    let alive = true;
    openAppPage(name, page || undefined, extra)
      .then((opened) => { if (alive) setState({ key, target: { path: opened.path, query: opened.query, page: opened } }); })
      .catch((error) => { if (alive) setState({ key, error }); });
    return () => { alive = false; };
  }, [asked, key, name, page, extra]);

  const current = asked && state?.key === key ? state : undefined;
  return {
    asked,
    loading: asked && current === undefined,
    target: current?.target,
    error: current?.error,
    retry: () => setAttempt((n) => n + 1),
  };
}
