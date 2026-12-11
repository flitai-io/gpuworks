import { useEffect, useRef } from "react";
import { Navigate, useLocation, useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { useManifestMenu } from "../extensions/featureAccess";
import { useSessionUser } from "../components/sessionUser";
import { cachedMenu } from "./menu/consoleMenu";
import { Spinner } from "../ui-kit/Spinner";

/** FALLBACK_LANDING is where the console opens when no menu, answered or remembered, names a start page. */
const FALLBACK_LANDING = "/dashboard";

/**
 * FirstPage is where the console opens, at / and after signing in: the
 * landing page the server chose for this viewer (ConsoleMenu.landing: the
 * administrator's choice when the viewer may use it, else the dashboard when
 * the viewer may read it, else the first page of the viewer's menu that is
 * not an extension's), so a viewer the server lets read little opens on a
 * page they can read instead of a refusal. Nothing is chosen here: the
 * server resolved the menu for the viewer's role and actions.
 *
 * It waits for the console manifest. When the manifest could not be read
 * (or missed its first-read deadline), it opens the landing of the menu
 * this user saw last on this browser, or the dashboard, and that start page
 * is provisional: LandingCorrection moves it once an answer comes. The
 * start page is chosen once, so a later answer never sends the viewer on
 * from FirstPage itself.
 */
export default function FirstPage() {
  const { t } = useTranslation();
  const { menu, status } = useManifestMenu();
  const username = useSessionUser()?.username;
  const chosen = useRef<{ to: string; provisional: boolean }>(undefined);
  if (status === "loading") return <Spinner label={t("consoleExtension.loading")} />;
  chosen.current ??= menu
    ? { to: menu.landing || FALLBACK_LANDING, provisional: false }
    : { to: cachedMenu(username)?.landing || FALLBACK_LANDING, provisional: true };
  return <Navigate to={chosen.current.to} replace state={chosen.current.provisional ? PROVISIONAL : undefined} />;
}

const PROVISIONAL = { provisionalLanding: true } as const;

/**
 * LandingCorrection moves a provisional start page (FirstPage) to the one
 * the manifest's answer gives, when that answer comes late, as long as the
 * viewer is still on it: following any link leaves the provisional entry
 * of the history behind, and nothing is moved.
 */
export function LandingCorrection() {
  const location = useLocation();
  const navigate = useNavigate();
  const { menu } = useManifestMenu();
  const provisional = (location.state as { provisionalLanding?: boolean } | null)?.provisionalLanding === true;
  useEffect(() => {
    if (provisional && menu) navigate(menu.landing || FALLBACK_LANDING, { replace: true });
  }, [provisional, menu, navigate]);
  return null;
}
