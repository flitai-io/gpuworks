import { useEffect } from "react";
import type { ReactNode } from "react";
import { Navigate, useLocation } from "react-router-dom";

// Where a sign-in returns to. A page the server serves outside the console
// (an app's web interface below /app/) sends a browser without a session to
// /login?next=<its path>; once signed in, the console goes back there. Only
// a path of this origin is followed: anything else signs in to the start
// page, so ?next= can never send the browser to another site.

const ORIGIN_PROBE = "http://console.invalid";

/**
 * The path ?next= asks to return to, or null when it is not a path of this
 * origin: it must start with a single "/" (no scheme, no host, no "//"),
 * hold no backslash, whitespace or control character, and not be the sign-in
 * page itself.
 */
export function safeNextPath(raw: string | null | undefined): string | null {
  if (!raw || !raw.startsWith("/") || raw.startsWith("//")) return null;
  if (/[\\\s\u0000-\u001f\u007f]/.test(raw)) return null;
  let url: URL;
  try {
    url = new URL(raw, ORIGIN_PROBE);
  } catch {
    return null;
  }
  if (url.origin !== ORIGIN_PROBE || url.pathname === "/login") return null;
  return url.pathname + url.search + url.hash;
}

/** Whether the server, not the console's router, serves path: an app's web interface. */
export function servedOutsideConsole(path: string): boolean {
  return path === "/app" || path.startsWith("/app/") || path.startsWith("/app?");
}

function leaveConsole(url: string) {
  window.location.replace(url);
}

/**
 * LoginReturn is /login once signed in: it goes on to ?next= when that is a
 * path of this origin, loading a page the server serves outside the console
 * in full, and renders fallback (the start page) otherwise.
 */
export default function LoginReturn({ fallback, leave = leaveConsole }: {
  /** What /login shows with nowhere (safe) to return to: the start page. */
  fallback: ReactNode;
  /** Loads a page outside the console; tests watch it. */
  leave?: (url: string) => void;
}) {
  const { search } = useLocation();
  const next = safeNextPath(new URLSearchParams(search).get("next"));
  const outside = next !== null && servedOutsideConsole(next);
  useEffect(() => {
    if (outside && next) leave(next);
  }, [outside, next, leave]);
  if (outside) return null;
  if (next === null) return <>{fallback}</>;
  return <Navigate to={next} replace />;
}
