import CopyButton from "../../components/CopyButton";
import { message } from "../../ui-kit/feedback";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { Facts } from "../../ui-kit/Facts";
import { Spinner } from "../../ui-kit/Spinner";
import { Switch } from "../../ui-kit/Switch";
import { Button } from "../../components/ui/button";
import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type ExperienceStatus } from "../../api";
import { apiErrorText } from "../../apiError";
import SettingsSection from "./SettingsSection";


export const EXPERIENCE_ANCHOR = "experience";

type Action = "on" | "off" | "reset" | "password";

/**
 * ExperienceCard is the switch for the experience environment: a separate
 * console on its own port with simulated nodes and data. Off, the card is
 * only its title and switch; on, it shows the entry link and the account. A
 * server without one (the environment's own console) answers 404 and the card
 * stays hidden.
 */
export default function ExperienceCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [status, setStatus] = useState<ExperienceStatus | null>(null);
  const [busy, setBusy] = useState<Action | "">("");

  const load = useCallback(() => {
    api.experience().then(setStatus).catch(() => setStatus(null));
  }, []);
  useEffect(load, [load]);
  // Keep the entry and account current: the environment may have been
  // restarted or its password changed from another tab.
  useEffect(() => {
    if (!status?.enabled) return;
    const id = window.setInterval(load, 10000);
    const onFocus = () => { if (document.visibilityState === "visible") load(); };
    document.addEventListener("visibilitychange", onFocus);
    window.addEventListener("focus", onFocus);
    return () => {
      window.clearInterval(id);
      document.removeEventListener("visibilitychange", onFocus);
      window.removeEventListener("focus", onFocus);
    };
  }, [status?.enabled, load]);
  // While it starts, poll until the console answers.
  useEffect(() => {
    if (!status?.enabled || status.ready) return;
    const id = window.setTimeout(load, 1500);
    return () => window.clearTimeout(id);
  }, [status, load]);

  if (!status) return null;
  const url = `${window.location.protocol}//${window.location.hostname}:${status.port}/`;
  const act = (action: Action) => {
    const call = {
      on: () => api.setExperienceEnabled(true),
      off: () => api.setExperienceEnabled(false),
      reset: api.resetExperience,
      password: api.rotateExperiencePassword,
    }[action];
    setBusy(action);
    return call()
      .then(setStatus)
      .catch((err) => message.error(apiErrorText(tCommon, err)))
      .finally(() => setBusy(""));
  };
  const toggle = (
    <Switch
      labelVisibility="sr-only" label={t("experience.title")}
      checked={status.enabled}
      aria-busy={busy === "on" || busy === "off" || (status.enabled && !status.ready)}
      disabled={busy === "on" || busy === "off" || (status.enabled && !status.ready)}
      onCheckedChange={(on) => act(on ? "on" : "off")}
    />
  );

  return (
    <SettingsSection id={EXPERIENCE_ANCHOR} title={t("experience.title")} extra={toggle}>
      {!status.enabled && status.error && <span className="text-fg-danger">{t("experience.exited", { error: status.error })}</span>}
      {status.enabled && !status.ready && (
        <Spinner label={t("experience.starting")} />
      )}
      {status.enabled && status.ready && (
        <div className="flex flex-col gap-3" style={{ width: "100%" }}>
          <Facts columns={1} framed={false} items={[
          { key: "address", label: t("experience.address"), value: <><a href={url} target="_blank" rel="noreferrer">{url} <ConsoleIcon.external className="inline size-4" /></a></> },
          { key: "user", label: t("experience.user"), value: <><span>{status.user}</span><CopyButton size="small" text={status.user} label={tCommon("copy.named", { name: t("experience.user") })} /></> },
          { key: "password", label: t("experience.password"), value: <><span>{status.password}</span>{status.password && <CopyButton size="small" text={status.password} label={tCommon("copy.named", { name: t("experience.password") })} />}</> },
        ]} />
          <span className="text-fg-muted">{t("experience.portHint", { port: status.port })}</span>
          <div className="flex items-center gap-2">
            <ConfirmPopover title={t("experience.resetConfirm")} onConfirm={() => act("reset")} trigger={
              <Button variant="secondary" loading={busy === "reset"}>{t("experience.reset")}</Button>
            } />
            <ConfirmPopover title={t("experience.passwordConfirm")} onConfirm={() => act("password")} trigger={
              <Button variant="secondary" loading={busy === "password"}>{t("experience.changePassword")}</Button>
            } />
          </div>
        </div>
      )}
    </SettingsSection>
  );
}
