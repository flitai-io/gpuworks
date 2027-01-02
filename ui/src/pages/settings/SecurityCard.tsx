import { HelpTip } from "../../ui-kit/HelpTip";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { Button } from "../../components/ui/button";
import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type SecuritySettings } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { Field, FieldDescription, FieldLabel } from "../../components/ui/field";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Switch } from "../../ui-kit/Switch";
import SettingsSection from "./SettingsSection";
import { followCard } from "./followCard";


/** SECURITY_ANCHOR is the fragment the playground links to (/settings#security). */
export const SECURITY_ANCHOR = "security";


export default function SecurityCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [previewNetwork, setPreviewNetwork] = useState<boolean>();
  const [openAccess, setOpenAccess] = useState<boolean>();
  const [hostAccess, setHostAccess] = useState<boolean>();
  const [verificationMode, setVerificationMode] = useState<SecuritySettings["high_risk_action_verification_mode"]>();
  const [guardMode, setGuardMode] = useState<SecuritySettings["webterm_guard_mode"]>();
  const [guardAuthMode, setGuardAuthMode] = useState<SecuritySettings["webterm_guard_auth_mode"]>();
  const [requireMFA, setRequireMFA] = useState<boolean>();
  // The policy as last read from (or written to) the server. Comparing against
  // it keeps a save to the switches the administrator actually moved, so the
  // partial PATCH never carries a stale value for the other one.
  const [stored, setStored] = useState<SecuritySettings>();
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const cardRef = useRef<HTMLDivElement>(null);

  const load = useCallback(() => api.securitySettings()
    .then((settings) => {
      setPreviewNetwork(settings.playground_preview_network);
      setOpenAccess(settings.inference_open_access);
      setHostAccess(settings.container_host_access);
      setVerificationMode(settings.high_risk_action_verification_mode ?? "off");
      setGuardMode(settings.webterm_guard_mode ?? "enforce");
      setGuardAuthMode(settings.webterm_guard_auth_mode ?? "auto");
      setRequireMFA(settings.require_mfa_for_privileged ?? false);
      setStored(settings);
      setLoadError("");
    })
    .catch((error) => setLoadError(apiErrorText(tCommon, error))), [tCommon]);

  useEffect(() => { void load(); }, [load]);
  // The card is rendered after navigation, so the browser's own jump to the
  // fragment happened against an empty page; and the cards above it load
  // their own data and grow afterwards. Follow the card while the page
  // settles, until the user scrolls on their own.
  useEffect(() => {
    if (window.location.hash === `#${SECURITY_ANCHOR}` && cardRef.current) return followCard(cardRef.current);
  }, []);

  // The backend patches only the fields it is given; send exactly the ones the
  // administrator changed since the last load or save.
  const pending: Partial<SecuritySettings> = {};
  if (stored) {
    if (previewNetwork !== undefined && previewNetwork !== stored.playground_preview_network) {
      pending.playground_preview_network = previewNetwork;
    }
    if (openAccess !== undefined && openAccess !== stored.inference_open_access) {
      pending.inference_open_access = openAccess;
    }
    if (hostAccess !== undefined && hostAccess !== stored.container_host_access) {
      pending.container_host_access = hostAccess;
    }
    if (verificationMode !== undefined && verificationMode !== (stored.high_risk_action_verification_mode ?? "off")) {
      pending.high_risk_action_verification_mode = verificationMode;
    }
    if (guardMode !== undefined && guardMode !== (stored.webterm_guard_mode ?? "enforce")) {
      pending.webterm_guard_mode = guardMode;
    }
    if (guardAuthMode !== undefined && guardAuthMode !== (stored.webterm_guard_auth_mode ?? "auto")) {
      pending.webterm_guard_auth_mode = guardAuthMode;
    }
    if (requireMFA !== undefined && requireMFA !== (stored.require_mfa_for_privileged ?? false)) {
      pending.require_mfa_for_privileged = requireMFA;
    }
  }
  const dirty = Object.keys(pending).length > 0;

  const save = async () => {
    if (!dirty) return;
    setSaving(true);
    try {
      const saved = await api.updateSecuritySettings(pending);
      setPreviewNetwork(saved.playground_preview_network);
      setOpenAccess(saved.inference_open_access);
      setHostAccess(saved.container_host_access);
      setVerificationMode(saved.high_risk_action_verification_mode ?? "off");
      setGuardMode(saved.webterm_guard_mode ?? "enforce");
      setGuardAuthMode(saved.webterm_guard_auth_mode ?? "auto");
      setRequireMFA(saved.require_mfa_for_privileged ?? false);
      setStored(saved);
      message.success(t("security.saved"));
    } catch (error) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };

  const loaded = previewNetwork !== undefined && openAccess !== undefined && hostAccess !== undefined;
  const hostAccessLocked = stored !== undefined && stored.allow_container_host_access === false;
  const switches = [
    { id: "security-preview-network", label: t("security.previewNetwork"), risk: t("security.previewNetworkRisk"), help: t("security.previewNetworkHelp"), checked: previewNetwork, onChange: setPreviewNetwork, locked: false, lockedHint: "" },
    { id: "security-inference-open-access", label: t("security.inferenceOpenAccess"), risk: t("security.inferenceOpenAccessRisk"), help: t("security.inferenceOpenAccessHelp"), checked: openAccess, onChange: setOpenAccess, locked: false, lockedHint: "" },
    { id: "security-container-host-access", label: t("security.containerHostAccess"), risk: t("security.containerHostAccessRisk"), help: t("security.containerHostAccessHelp"), checked: hostAccess, onChange: setHostAccess, locked: hostAccessLocked, lockedHint: t("security.containerHostAccessLockedByServerConfig") },
    { id: "security-require-mfa-privileged", label: t("security.requireMFAForPrivileged"), risk: t("security.requireMFAForPrivilegedRisk"), help: t("security.requireMFAForPrivilegedHelp"), checked: requireMFA, onChange: setRequireMFA, locked: false, lockedHint: "" },
  ];
  const verificationOptions = [
    { value: "off", label: t("security.stepUpOff") },
    { value: "password", label: t("security.stepUpPassword") },
    { value: "totp", label: t("security.stepUpTOTP") },
    { value: "password_and_totp", label: t("security.stepUpPasswordAndTOTP") },
  ];
  const guardModeOptions = [
    { value: "enforce", label: t("security.guardModeEnforce") },
    { value: "observe", label: t("security.guardModeObserve") },
    { value: "off", label: t("security.guardModeOff") },
  ];
  const guardAuthOptions = [
    { value: "auto", label: t("security.guardAuthAuto") },
    { value: "password", label: t("security.stepUpPassword") },
    { value: "totp", label: t("security.stepUpTOTP") },
    { value: "password_and_totp", label: t("security.stepUpPasswordAndTOTP") },
  ];
  // The server says which values its configuration file leaves open.
  const allowedOptions = (options: { value: string; label: string }[], allowed?: string[]) =>
    allowed ? options.filter(({ value }) => allowed.includes(value)) : options;
  const openVerificationOptions = allowedOptions(verificationOptions, stored?.high_risk_action_verification_modes);
  const openGuardModeOptions = allowedOptions(guardModeOptions, stored?.webterm_guard_modes);
  const openGuardAuthOptions = allowedOptions(guardAuthOptions, stored?.webterm_guard_auth_modes);
  return (
    <div id={SECURITY_ANCHOR} ref={cardRef}>
      <SettingsSection
        title={t("security.title")}
        extra={<Button loading={saving} disabled={!isAdmin || !loaded || !dirty} onClick={() => void save()}>{t("common.save")}</Button>}
      >
        <div className="flex flex-col w-full gap-2">
          {loadError && <Notice tone="danger" title={loadError} action={<Button variant="secondary" size="sm" onClick={() => void load()}>{tCommon("actions.retry")}</Button>} />}
          {!isAdmin && <Notice tone="info" title={t("security.adminOnly")} />}
          <div className="flex flex-col gap-4">
            {switches.map(({ id, label, risk, help, checked, onChange, locked, lockedHint }) => (
              <Field key={id}>
                <Switch
                  id={id}
                  label={label}
                  className="w-fit p-0"
                  checked={checked ?? false}
                  aria-busy={!loaded && !loadError}
                  disabled={!isAdmin || !loaded || locked}
                  onCheckedChange={onChange}
                />
                <FieldDescription>{locked ? lockedHint : risk} <HelpTip content={help} /></FieldDescription>
              </Field>
            ))}
            <Field>
              <FieldLabel htmlFor="security-high-risk-verification-mode">{t("security.stepUpMode")}</FieldLabel>
              <div className="w-fit min-w-[240px]">
                <OptionSelect
                  id="security-high-risk-verification-mode"
                  aria-label={t("security.stepUpMode")}
                  value={verificationMode ?? "off"}
                  options={openVerificationOptions}
                  disabled={!isAdmin || !loaded || openVerificationOptions.length < 2}
                  onChange={(value) => setVerificationMode(value as SecuritySettings["high_risk_action_verification_mode"])}
                />
              </div>
              <FieldDescription>{t("security.stepUpHint")}{openVerificationOptions.length < verificationOptions.length && <> {t("security.floorByServerConfig", { key: "high_risk_action_verification_min_mode" })}</>} <HelpTip content={t("security.stepUpHelp")} /></FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="security-webterm-guard-mode">{t("security.webTermGuardMode")}</FieldLabel>
              <div className="w-fit min-w-[240px]">
                <OptionSelect
                  id="security-webterm-guard-mode"
                  aria-label={t("security.webTermGuardMode")}
                  value={guardMode ?? "enforce"}
                  options={openGuardModeOptions}
                  disabled={!isAdmin || !loaded || openGuardModeOptions.length < 2}
                  onChange={(value) => setGuardMode(value as SecuritySettings["webterm_guard_mode"])}
                />
              </div>
              <FieldDescription>{t("security.webTermGuardModeHint")}{openGuardModeOptions.length < guardModeOptions.length && <> {t("security.floorByServerConfig", { key: "webterm_guard_min_mode" })}</>} <HelpTip content={t("security.webTermGuardModeHelp")} /></FieldDescription>
            </Field>
            <Field>
              <FieldLabel htmlFor="security-webterm-guard-auth">{t("security.webTermGuardAuth")}</FieldLabel>
              <div className="w-fit min-w-[240px]">
                <OptionSelect
                  id="security-webterm-guard-auth"
                  aria-label={t("security.webTermGuardAuth")}
                  value={guardAuthMode ?? "auto"}
                  options={openGuardAuthOptions}
                  disabled={!isAdmin || !loaded || guardMode !== "enforce"}
                  onChange={(value) => setGuardAuthMode(value as SecuritySettings["webterm_guard_auth_mode"])}
                />
              </div>
              <FieldDescription>{t("security.webTermGuardAuthHint")}{openGuardAuthOptions.length < guardAuthOptions.length && <> {t("security.floorByServerConfig", { key: "high_risk_action_verification_min_mode" })}</>} <HelpTip content={t("security.webTermGuardAuthHelp")} /></FieldDescription>
            </Field>
          </div>
        </div>
      </SettingsSection>
    </div>
  );
}
