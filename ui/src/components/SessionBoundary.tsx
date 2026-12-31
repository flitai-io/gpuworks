import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { APIError, apiResponseError } from "../apiError";
import LoginPage, { SignInMethods, signInPageTenant } from "../pages/LoginPage";
import type { AuthUser } from "../api";
import { SessionUserContext, SessionUserUpdateContext } from "./sessionUser";
import { forgetConsoleManifest, loadConsoleManifest } from "../extensions/featureAccess";
import { announceAuthenticatedIfExpired, notifySessionAuthenticated, notifySessionExpired, startSessionActivity, subscribeSessionChanges } from "../session";
import { cancelStepUp } from "../stepUp";
import { Button } from "./ui/button";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "./ui/dialog";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";

/**
 * SessionBoundary shows the sign-in page until a session exists and the
 * console after. onLogout runs after a sign-out the server confirmed, with
 * the sign-in page of the account's tenant as /auth/me gave it.
 */
export default function SessionBoundary({ children, onLogout }: { children: (logout: () => Promise<void>) => ReactNode; onLogout?: (signInPath?: string) => void }) {
  const { t } = useTranslation("auth");
  const [authenticated, setAuthenticated] = useState<boolean | null>(null);
  const [expired, setExpired] = useState(false);
  const [error, setError] = useState("");
  const [checking, setChecking] = useState(false);
  const [user, setUser] = useState<AuthUser>();
  const request = useRef<AbortController>(undefined);
  const externalSignInOpened = useRef(false);
  // signedIn is who /auth/me last said is signed in, kept through a sign-out
  // or an expiry, so a sign-in as someone else is noticed however it came:
  // this page's form, the expired-session modal or another tab.
  const signedIn = useRef<string>(undefined);

  const checkSession = useCallback(async () => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setChecking(true);
    setError("");
    try {
      const response = await fetch("/api/v1/auth/me", { credentials: "include", signal: controller.signal });
      if (controller.signal.aborted) return;
      if (!response.ok) {
        const failure = await apiResponseError(response, "");
        if (failure instanceof APIError && failure.status === 401 && failure.code === "AUTHENTICATION_REQUIRED") {
          setAuthenticated((current) => current === true ? current : false);
          return;
        }
        throw failure;
      }
      const me = await response.json().catch(() => undefined) as AuthUser | undefined;
      if (controller.signal.aborted) return;
      const who = me && typeof me.username === "string" ? `${me.tenant?.id ?? ""}/${me.id}` : undefined;
      if (who !== undefined && signedIn.current !== undefined && who !== signedIn.current) {
        // Another user, or another tenant: nothing the console manifest
        // granted the previous one may show, even if this user's read
        // fails (a failed first read grants nothing).
        forgetConsoleManifest();
        void loadConsoleManifest();
      }
      if (who !== undefined) signedIn.current = who;
      setUser(me && typeof me.username === "string" ? me : undefined);
      setAuthenticated(true);
      setExpired(false);
      externalSignInOpened.current = false;
      announceAuthenticatedIfExpired();
    } catch {
      if (!controller.signal.aborted) setError("sessionUnavailable");
    } finally {
      if (request.current === controller) setChecking(false);
    }
  }, []);

  useEffect(() => {
    const unsubscribe = subscribeSessionChanges((change) => {
      if (change === "authenticated") { void checkSession(); return; }
      cancelStepUp();
      request.current?.abort();
      setChecking(false);
      setExpired(true);
      setAuthenticated((current) => current === null ? false : current);
    });
    void checkSession();
    return () => { unsubscribe(); request.current?.abort(); };
  }, [checkSession]);

  useEffect(() => {
    if (authenticated && !expired) return startSessionActivity();
  }, [authenticated, expired]);

  useEffect(() => {
    if (!expired) { externalSignInOpened.current = false; return; }
    // Fallback when browser storage events are unavailable: once the viewer
    // opened an identity source in another tab and returns here, check whether
    // the session is valid again.
    const onVisible = () => {
      if (document.visibilityState === "visible" && externalSignInOpened.current) void checkSession();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, [checkSession, expired]);

  async function logout() {
    try {
      const response = await fetch("/api/v1/auth/logout", { method: "POST", credentials: "include" });
      if (!response.ok) throw await apiResponseError(response, "");
      onLogout?.(user?.tenant?.sign_in_path);
      cancelStepUp();
      request.current?.abort();
      setUser(undefined);
      setAuthenticated(false);
      setError("");
      forgetConsoleManifest();
      notifySessionExpired();
    } catch {
      setError("logoutFailed");
    }
  }

  // Whoever signed in may not be who was signed in before: the pages ask
  // /auth/me themselves until the session check that
  // notifySessionAuthenticated starts has read the new user.
  const loggedIn = () => {
    setUser(undefined);
    setAuthenticated(true);
    setExpired(false);
    setError("");
    notifySessionAuthenticated();
  };

  if (authenticated === null) return (
    <main className="auth-page">
      {error ? (
        <Notice
          tone="danger"
          role="alert"
          title={t(error)}
          action={<Button type="button" variant="tertiary" size="sm" onClick={() => void checkSession()} loading={checking}>{t("retry")}</Button>}
        />
      ) : (
        <Spinner label={t("checkingSession")} />
      )}
    </main>
  );
  if (!authenticated) return <LoginPage onLogin={loggedIn} />;

  return <>
    {error && (
      <Notice
        tone="danger"
        role="alert"
        className="rounded-none"
        title={t(error)}
        action={<Button type="button" variant="tertiary" size="sm" onClick={() => void checkSession()} loading={checking}>{t("retry")}</Button>}
      />
    )}
    <SessionUserUpdateContext.Provider value={setUser}><SessionUserContext.Provider value={user}>{children(logout)}</SessionUserContext.Provider></SessionUserUpdateContext.Provider>
    <Dialog open={expired} disablePointerDismissal onOpenChange={(next, details) => { if (!next) details.cancel(); }}>
      <DialogContent nestedBackdrop size="md" showCloseButton={false}>
        <DialogHeader className="pr-0">
          <DialogTitle>{t("sessionExpiredTitle")}</DialogTitle>
          <DialogDescription>{t("sessionExpiredDescription")}</DialogDescription>
        </DialogHeader>
        {expired && (
          <SignInMethods
            mode="modal"
            onLogin={loggedIn}
            tenant={user?.tenant?.sign_in_path === "/login" ? undefined : (user?.tenant?.slug ?? signInPageTenant())}
            onExternalStart={() => { externalSignInOpened.current = true; }}
          />
        )}
      </DialogContent>
    </Dialog>
  </>;
}
