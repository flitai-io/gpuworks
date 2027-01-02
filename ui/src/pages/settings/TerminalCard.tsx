import { useEffect, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unreadableSetting } from "../../api";
import { apiErrorText } from "../../apiError";
import { defaultTerminalSettings, type TerminalSettings } from "../../terminal";
import { Button } from "@/components/ui/button";
import { Field, FieldDescription } from "@/components/ui/field";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Switch } from "../../ui-kit/Switch";
import { message } from "../../ui-kit/feedback";
import SettingsSection from "./SettingsSection";

type TerminalDraft = {
  enabled: boolean;
  host_enabled: boolean;
  container_enabled: boolean;
  allowed_cidrs: string[];
  idle_timeout_min: number | null;
  grace_sec: number | null;
  max_per_node: number | null;
  max_global: number | null;
};

function parseCIDRText(text: string): string[] {
  return text
    .split(/[\r\n,]+/)
    .map((entry) => entry.trim())
    .filter(Boolean);
}

function TerminalNumberField({ label, help, value, min, max, onChange }: {
  label: string;
  help: string;
  value: number | null;
  min: number;
  max: number;
  onChange: (v: number | null) => void;
}) {
  const id = useId();
  const cleared = useRef(false);
  const settle = () => {
    if (cleared.current) onChange(min);
    else if (value != null && (value < min || value > max)) onChange(Math.min(max, Math.max(min, value)));
    cleared.current = false;
  };
  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="inline-flex items-center gap-1">
        <label htmlFor={id} className="text-body font-medium text-fg-default">{label}</label>
        <HelpTip content={help} />
      </div>
      <NumberInput
        id={id}
        min={min}
        max={max}
        value={value}
        onChange={(next) => { cleared.current = next == null; onChange(next); }}
        onBlur={settle}
        onKeyDown={(event) => { if (event.key === "Enter") settle(); }}
        className="w-40"
      />
    </div>
  );
}

export default function TerminalCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [cfg, setCfg] = useState<TerminalDraft>(defaultTerminalSettings);
  const [cidrsText, setCidrsText] = useState("");
  const [maxMode, setMaxMode] = useState<"off" | "container" | "host">("host");
  const [saving, setSaving] = useState(false);
  const [disconnecting, setDisconnecting] = useState(false);
  const savingRef = useRef(false);
  const cidrsId = useId();

  useEffect(() => {
    let cancelled = false;
    api.settings()
      .then((settings) => {
        if (cancelled) return;
        // Only a stored policy object is laid over the defaults: a marker, a
        // string or an array would add keys the server refuses on save.
        const value: unknown = settings?.terminal;
        if (typeof value !== "object" || value === null || Array.isArray(value) || unreadableSetting(value)) return;
        const partial = value as Partial<TerminalSettings>;
        const cidrs = Array.isArray(partial.allowed_cidrs)
          ? partial.allowed_cidrs.filter((item): item is string => typeof item === "string")
          : defaultTerminalSettings.allowed_cidrs;
        setCfg((current) => ({ ...current, ...partial, allowed_cidrs: cidrs }));
        setCidrsText(cidrs.join("\n"));
      })
      .catch(() => {});
    api.securitySettings()
      .then((sec) => {
        if (!cancelled && sec.webterm_max_mode) setMaxMode(sec.webterm_max_mode);
      })
      .catch(() => {});
    return () => { cancelled = true; };
  }, []);

  const save = async () => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    try {
      const parsedCIDRs = parseCIDRText(cidrsText);
      const payload: TerminalDraft = {
        ...cfg,
        allowed_cidrs: parsedCIDRs,
      };
      await api.putSetting("terminal", payload);
      setCfg(payload);
      setCidrsText(parsedCIDRs.join("\n"));
      message.success(t("terminal.saved"));
    } catch (e) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, e) }));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  const disconnectAll = async () => {
    setDisconnecting(true);
    try {
      const res = await api.disconnectAllTerminalSessions();
      message.success(res.disconnected > 0 ? t("terminal.disconnectedCount", { count: res.disconnected }) : t("terminal.noActiveSessions"));
    } catch (e) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, e) }));
    } finally {
      setDisconnecting(false);
    }
  };

  return (
    <SettingsSection
      title={t("terminal.title")}
      extra={(
        <div className="flex items-center gap-2">
          <Button variant="secondary" loading={disconnecting} onClick={() => void disconnectAll()}>{t("terminal.disconnectAll")}</Button>
          <Button variant="primary" loading={saving} onClick={() => void save()}>{t("common.save")}</Button>
        </div>
      )}
    >
      <div className="flex w-full flex-col gap-3">
        {maxMode !== "host" && (
          <Notice tone="info" title={t(maxMode === "off" ? "terminal.maxModeOff" : "terminal.maxModeContainer")} />
        )}
        <p className="m-0 text-body text-fg-muted">
          {t("terminal.description")}{" "}
          <strong className="font-semibold text-fg-default">{t("terminal.privacy")}</strong>{" "}
          <HelpTip content={t("terminal.auditHelp")} />
        </p>
        <div className="flex flex-col gap-3">
          <Field>
            <Switch
              id="terminal-enabled"
              label={t("terminal.enabled")}
              className="w-fit p-0"
              checked={cfg.enabled}
              onCheckedChange={(enabled) => setCfg((c) => ({ ...c, enabled }))}
            />
            <FieldDescription>{t("terminal.enabledHint")} <HelpTip content={t("terminal.enabledHelp")} /></FieldDescription>
          </Field>
          <Field>
            <Switch
              id="terminal-host-enabled"
              label={t("terminal.hostEnabled")}
              className="w-fit p-0"
              checked={cfg.host_enabled}
              disabled={!cfg.enabled || maxMode !== "host"}
              onCheckedChange={(host_enabled) => setCfg((c) => ({ ...c, host_enabled }))}
            />
            <FieldDescription>{t("terminal.hostEnabledHint")} <HelpTip content={t("terminal.hostEnabledHelp")} /></FieldDescription>
          </Field>
          <Field>
            <Switch
              id="terminal-container-enabled"
              label={t("terminal.containerEnabled")}
              className="w-fit p-0"
              checked={cfg.container_enabled}
              disabled={!cfg.enabled || maxMode === "off"}
              onCheckedChange={(container_enabled) => setCfg((c) => ({ ...c, container_enabled }))}
            />
            <FieldDescription>{t("terminal.containerEnabledHint")} <HelpTip content={t("terminal.containerEnabledHelp")} /></FieldDescription>
          </Field>
          <Field>
            <div className="inline-flex items-center gap-1">
              <label htmlFor={cidrsId} className="text-body font-medium text-fg-default">{t("terminal.allowedCIDRs")}</label>
              <HelpTip content={t("terminal.allowedCIDRsHelp")} />
            </div>
            <AutoTextarea
              id={cidrsId}
              minRows={3}
              maxRows={10}
              className="max-w-md font-mono"
              placeholder={t("terminal.allowedCIDRsPlaceholder")}
              value={cidrsText}
              onChange={(event) => setCidrsText(event.target.value)}
            />
            <FieldDescription>{t("terminal.allowedCIDRsHint")}</FieldDescription>
          </Field>
          <TerminalNumberField
            label={t("terminal.idle")}
            help={t("terminal.idleHelp")}
            value={cfg.idle_timeout_min}
            min={1}
            max={1440}
            onChange={(v) => setCfg((c) => ({ ...c, idle_timeout_min: v }))}
          />
          <TerminalNumberField
            label={t("terminal.grace")}
            help={t("terminal.graceHelp")}
            value={cfg.grace_sec}
            min={1}
            max={120}
            onChange={(v) => setCfg((c) => ({ ...c, grace_sec: v }))}
          />
          <TerminalNumberField
            label={t("terminal.nodeLimit")}
            help={t("terminal.nodeLimitHelp")}
            value={cfg.max_per_node}
            min={1}
            max={64}
            onChange={(v) => setCfg((c) => ({ ...c, max_per_node: v }))}
          />
          <TerminalNumberField
            label={t("terminal.globalLimit")}
            help={t("terminal.globalLimitHelp")}
            value={cfg.max_global}
            min={1}
            max={512}
            onChange={(v) => setCfg((c) => ({ ...c, max_global: v }))}
          />
        </div>
      </div>
    </SettingsSection>
  );
}
