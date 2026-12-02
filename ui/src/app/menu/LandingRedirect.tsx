import { Navigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { Spinner } from "../../ui-kit/Spinner";
import { useConsoleNavGroups } from "../../extensions/shell";

/** FALLBACK_LANDING is where "/" goes when the server's menu cannot be read. */
const FALLBACK_LANDING = "/dashboard";

/**
 * LandingRedirect answers "/": it opens the landing page the server chose for
 * this viewer (the administrator's choice, or the first page the viewer's
 * menu shows), waiting for the menu rather than opening a default and
 * jumping.
 */
export default function LandingRedirect() {
  const { t } = useTranslation();
  const { landing, status } = useConsoleNavGroups();
  if (status === "loading") return <Spinner label={t("consoleExtension.loading")} />;
  return <Navigate to={landing || FALLBACK_LANDING} replace />;
}
