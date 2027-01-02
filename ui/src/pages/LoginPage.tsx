import { useEffect, useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { zodResolver } from "@hookform/resolvers/zod";
import { api } from "../api";
import { APIError, apiErrorText, productMessageText } from "../apiError";
import type { SignInOptions } from "../api";
import ColorModeSwitcher from "../components/ColorModeSwitcher";
import LanguageSwitcher from "../components/LanguageSwitcher";
import ForgotPasswordHint from "../components/ForgotPasswordHint";
import { BrandMark, useBranding, useDocumentBranding } from "../branding";
import { Button } from "../components/ui/button";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../components/ui/input-group";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { FormField } from "../ui-kit/form/FormField";
import { formSubmit } from "../ui-kit/form/submit";
import { Notice } from "../ui-kit/Notice";
import LoginMFAStep, { type MFAChallenge } from "./LoginMFAStep";
import LoginMFAEnrollStep from "./LoginMFAEnrollStep";
import { throttledText } from "./loginErrors";

const ServerIcon = ConsoleIcon.nodes;
const UserIcon = ConsoleIcon.account;
const LockIcon = ConsoleIcon.locked;

/**
 * The slug of the tenant whose sign-in page this is, from /t/<slug>/login;
 * undefined on /login and every other address, which sign in to the
 * default tenant. Which tenant has the slug is the server's to say.
 */
export function signInPageTenant(pathname: string = window.location.pathname): string | undefined {
  const match = /^\/t\/([^/]+)\/login\/?$/.exec(pathname);
  if (!match) return undefined;
  try {
    return decodeURIComponent(match[1]);
  } catch {
    return match[1];
  }
}

export default function LoginPage({ onLogin }: { onLogin: () => void }) {
  const { t } = useTranslation("auth");
  // The page is its address: going to another tenant's page renders it again.
  const [, setAddress] = useState(window.location.pathname);
  const branding = useBranding();
  useDocumentBranding(branding);
  // Start the server's update check while the administrator signs in; the
  // header reads the result afterwards. Nothing here depends on it.
  useEffect(() => {
    api.prefetchUpdates().catch(() => {});
  }, []);

  return (
    <main className="auth-page">
      <div className="auth-page-controls"><ColorModeSwitcher /><LanguageSwitcher /></div>
      <div className="auth-shell">
        <section className="auth-brand-panel" aria-label={t("productInfo", { product: branding.productName })}>
          <div className="auth-brand-content">
            <BrandMark logo={branding.logo} logoDark={branding.logoDark} label={branding.productName} />
            {/* The built-in wordmark already spells the default name. */}
            {branding.productNameSet && <div className="auth-brand-name">{branding.productName}</div>}
            <div className="auth-brand-copy">{branding.loginDescription}</div>
          </div>
        </section>

        <section className="auth-form-panel">
          <ServerIcon size={24} className="mb-4 text-fg-brand" aria-hidden="true" />
          <h2 className="auth-title font-semibold">{t("title")}</h2>
          <SignInMethods
            onLogin={onLogin}
            tenant={signInPageTenant()}
            onReturn={(path) => { window.history.replaceState(window.history.state, "", path); setAddress(path); }}
          />
        </section>
      </div>
    </main>
  );
}

/**
 * The password form and the identity sources the server offers, as
 * GET /api/v1/auth/sign-in-options says. Until it answers, or if it fails,
 * the password form alone is shown: the server decides who may use it. A
 * failed read says so and can be retried, since the entries it would list
 * may be the only way in for most people. On a tenant's page (tenant is its
 * slug) the server names the tenant, or answers that no tenant has the
 * slug, and then the page offers no form, only the default tenant's page.
 * When a refused sign-in began on a tenant's page but left the browser on
 * /login, the server says which page (return_path); onReturn goes there, and
 * that page shows the refusal.
 */
export function SignInMethods({ onLogin, tenant, onReturn, mode = "page", onExternalStart }: {
  onLogin: () => void;
  tenant?: string;
  onReturn?: (path: string) => void;
  mode?: "page" | "modal";
  onExternalStart?: () => void;
}) {
  const { t } = useTranslation("auth");
  const { t: tCommon } = useTranslation("common");
  const [options, setOptions] = useState<SignInOptions | null>(null);
  const [failed, setFailed] = useState(false);
  const [missing, setMissing] = useState<APIError | null>(null);
  const [attempt, setAttempt] = useState(0);
  const [showPassword, setShowPassword] = useState(false);
  const onReturnRef = useRef(onReturn);
  onReturnRef.current = onReturn;
  const inModal = mode === "modal";
  useEffect(() => {
    let alive = true;
    setFailed(false);
    setMissing(null);
    api.signInOptions(tenant)
      .then((o) => {
        if (!alive) return;
        // Only a tenant's sign-in page of this console is followed, and never
        // from the in-page expired-session modal, which keeps the user's page.
        if (!inModal && onReturnRef.current && o.return_path && tenant === undefined && signInPageTenant(o.return_path) !== undefined) onReturnRef.current(o.return_path);
        else setOptions(o);
      })
      .catch((err: unknown) => {
        if (!alive) return;
        // Only the server's word that the page's tenant does not exist
        // takes the form away; any other failure keeps it, with a retry.
        if (tenant !== undefined && err instanceof APIError && err.code === "TENANT_NOT_FOUND") setMissing(err);
        else setFailed(true);
      });
    return () => { alive = false; };
  }, [attempt, inModal, tenant]);

  const linkTarget = inModal ? { target: "_blank", rel: "noopener noreferrer" } : {};
  const defaultTenantLink = (
    <Button asChild variant="tertiary" size="lg" className="w-full"><a href="/login" {...linkTarget}>{t("defaultTenantSignIn")}</a></Button>
  );
  if (missing) return (
    <>
      <p role="alert" className="mb-3 text-body text-fg-danger">{apiErrorText(tCommon, missing)}</p>
      {defaultTenantLink}
    </>
  );

  const entries = options?.entries ?? [];
  // The refusal of this browser's last sign-in through an identity source,
  // as the server reads it from its cookie; the address bar plays no part.
  const refusal = options?.refusal;
  // The server folds the form when only local administrators use a password;
  // it stays one click away, since they must always be able to sign in.
  const passwordFolded = options?.password_form === "folded" && !showPassword;
  // On a tenant's page where no account has a use for a password, the server
  // hides the form altogether.
  const passwordOffered = !passwordFolded && options?.password_form !== "hidden";
  // With no source to sign in through either, the page has no way in: it leads
  // to the default tenant's, where the local administrators sign in.
  const noWayIn = options?.password_form === "hidden" && entries.length === 0;
  return (
    <>
      {options?.tenant && <p className="mb-3 text-body text-fg-default">{t("currentTenant", { name: options.tenant.name })}</p>}
      {failed && (
        <div role="alert" className="mb-3 flex items-center justify-between gap-2 text-body text-fg-danger">
          <span>{t("signInOptionsFailed")}</span>
          <Button type="button" variant="tertiary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>
        </div>
      )}
      {refusal && <p role="alert" className="mb-3 text-body text-fg-danger">{productMessageText(tCommon, refusal)}</p>}
      {options?.notice && <p role="status" className="mb-3 text-body text-fg-muted">{productMessageText(tCommon, options.notice)}</p>}
      {noWayIn && defaultTenantLink}
      {passwordOffered && <LoginForm onLogin={onLogin} tenant={tenant} />}
      {entries.length > 0 && (
        <nav aria-label={t("signInWithOthers")} className="mt-4 flex flex-col gap-2">
          {passwordOffered && <p className="text-label text-fg-muted text-center">{t("signInWithOthers")}</p>}
          {entries.map((e) => (
            <Button key={e.source} asChild variant="tertiary" size="lg">
              <a href={e.url} {...linkTarget} onClick={inModal ? () => onExternalStart?.() : undefined}>{e.label}</a>
            </Button>
          ))}
        </nav>
      )}
      {passwordFolded && (
        <Button type="button" variant="link" size="md" className="mt-3 w-full" onClick={() => setShowPassword(true)}>{t("localAdminSignIn")}</Button>
      )}
    </>
  );
}

/**
 * The sign-in form; tenant is the slug of the account's tenant, sent with the
 * sign-in, none for the default tenant. An account with second factors does not
 * get a session from its password: the server answers with a ticket and the
 * form asks for a code (LoginMFAStep). Only the ticket is kept, not the password.
 */
export function LoginForm({ onLogin, tenant }: { onLogin: () => void; tenant?: string }) {
  const [challenge, setChallenge] = useState<MFAChallenge | null>(null);
  // The username the password step starts with, and why the person is back on it.
  const [username, setUsername] = useState("");
  const [notice, setNotice] = useState("");

  if (challenge) {
    if (challenge.nextStep === "mfa_enroll") {
      return (
        <LoginMFAEnrollStep
          challenge={challenge}
          tenant={tenant}
          onLogin={onLogin}
          onBack={() => { setChallenge(null); setNotice(""); }}
          onExpired={(message) => { setChallenge(null); setNotice(message); }}
        />
      );
    }
    return (
      <LoginMFAStep
        challenge={challenge}
        tenant={tenant}
        onLogin={onLogin}
        onBack={() => { setChallenge(null); setNotice(""); }}
        onExpired={(message) => { setChallenge(null); setNotice(message); }}
      />
    );
  }
  return (
    <PasswordStep
      tenant={tenant}
      username={username}
      notice={notice}
      onLogin={onLogin}
      onChallenge={(next) => { setUsername(next.username); setNotice(""); setChallenge(next); }}
    />
  );
}

type PasswordValues = { username: string; password: string };

function PasswordStep({ tenant, username, notice, onLogin, onChallenge }: {
  tenant?: string;
  username: string;
  notice: string;
  onLogin: () => void;
  onChallenge: (challenge: MFAChallenge) => void;
}) {
  const { t } = useTranslation("auth");
  const { t: tCommon } = useTranslation("common");
  const schema = z.object({
    username: z.string().refine((value) => value.trim().length > 0, t("usernameRequired")),
    password: z.string().refine((value) => value.trim().length > 0, t("passwordRequired")),
  });
  const formRef = useRef<HTMLFormElement>(null);
  const form = useForm<PasswordValues>({
    mode: "onChange",
    resolver: zodResolver(schema),
    shouldFocusError: false,
    defaultValues: { username, password: "" },
  });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState(notice);
  const [passwordShown, setPasswordShown] = useState(false);
  const VisibilityIcon = passwordShown ? ConsoleIcon.hide : ConsoleIcon.show;

  async function submit(values: PasswordValues) {
    if (loading) return;
    setLoading(true);
    setError("");
    try {
      const res = await fetch("/api/v1/auth/login", {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(tenant === undefined ? values : { ...values, tenant }),
      });
      if (res.status === 429) {
        setError(throttledText(t, res));
        return;
      }
      if (!res.ok) {
        setError(t(res.status === 401 ? "invalidCredentials" : "failed"));
        return;
      }
      const next = await mfaChallenge(res, values.username);
      if (next) onChallenge(next);
      else onLogin();
    } catch {
      setError(t("failed"));
    } finally {
      setLoading(false);
    }
  }

  return (
    <form ref={formRef} noValidate onSubmit={formSubmit(form, () => formRef.current, submit)} className="flex flex-col">
      <div className="mb-5 flex flex-col gap-5">
        <FormField control={form.control} name="username" label={t("username")}>
          {(binding) => (
            <InputGroup size="lg">
              <InputGroupAddon><UserIcon aria-hidden="true" /></InputGroupAddon>
              <InputGroupInput
                {...binding}
                aria-required={true}
                placeholder={t("username")}
                autoComplete="username"
                onChange={(event) => { binding.onChange(event); if (error) setError(""); }}
              />
            </InputGroup>
          )}
        </FormField>
        <FormField control={form.control} name="password" label={t("password")}>
          {(binding) => (
            <InputGroup size="lg">
              <InputGroupAddon><LockIcon aria-hidden="true" /></InputGroupAddon>
              <InputGroupInput
                {...binding}
                // Keep the password input uncontrolled so React never writes the secret into the DOM value attribute.
                value={undefined}
                type={passwordShown ? "text" : "password"}
                aria-required={true}
                placeholder={t("password")}
                autoComplete="current-password"
                spellCheck={false}
                autoCapitalize="off"
                autoCorrect="off"
                onChange={(event) => { binding.onChange(event); if (error) setError(""); }}
              />
              <InputGroupAddon align="inline-end">
                <InputGroupButton
                  iconOnly
                  aria-label={tCommon(passwordShown ? "actions.hidePassword" : "actions.showPassword")}
                  aria-pressed={passwordShown}
                  onMouseDown={event => event.preventDefault()}
                  onMouseUp={event => event.preventDefault()}
                  onClick={() => setPasswordShown((shown) => !shown)}
                >
                  <VisibilityIcon aria-hidden="true" />
                </InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
          )}
        </FormField>
      </div>
      <div className="auth-error-slot">
        {error && <Notice tone="danger" role="alert" title={error} />}
      </div>
      <Button className="auth-submit" variant="primary" size="lg" type="submit" loading={loading}>
        {t("submit")}
      </Button>
      <ForgotPasswordHint />
    </form>
  );
}

/** The ticket of a 200 sign-in answer that asks for a second factor ("mfa") or mandatory enrollment ("mfa_enroll"); null for a signed-in answer. */
async function mfaChallenge(res: Response, username: string): Promise<MFAChallenge | null> {
  let body: { next_step?: unknown; ticket?: unknown; methods?: unknown };
  try {
    body = await res.json();
  } catch {
    return null;
  }
  if ((body?.next_step !== "mfa" && body?.next_step !== "mfa_enroll") || typeof body.ticket !== "string") return null;
  const methods = Array.isArray(body.methods) ? body.methods.filter((m): m is string => typeof m === "string") : [];
  return { nextStep: body.next_step, ticket: body.ticket, methods, username };
}
