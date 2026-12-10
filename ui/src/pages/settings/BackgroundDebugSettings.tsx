import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import type { BackgroundDebugPolicy, BackgroundDebugState } from "../../diagnosticsApi";
import { Button } from "../../components/ui/button";
import { Card, CardHeader, CardTitle, CardAction, CardContent } from "../../components/ui/card";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { InputGroup, InputGroupAddon, InputGroupInput, InputGroupText } from "../../components/ui/input-group";
import { Switch } from "../../components/ui/switch";
import { Notice } from "../../ui-kit/Notice";

function withinLimit(value: number, min: number, max: number) {
  return Number.isInteger(value) && value >= min && value <= max;
}

function withEnabled({ retention_minutes, server_max_mib, agent_max_mib }: BackgroundDebugPolicy, enabled: boolean): BackgroundDebugPolicy {
  return { enabled, retention_minutes, server_max_mib, agent_max_mib };
}

function Quantity({ label, value, min, max, unit, onChange, submitted }: {
  label: string; value: number; min: number; max: number; unit: "minutes" | "mib";
  onChange: (value: number) => void; submitted: boolean;
}) {
  const { t } = useTranslation("settings");
  const hint = useId();
  const invalid = (submitted || Number.isFinite(value)) && !withinLimit(value, min, max);
  const range = { min, max, gib: max / 1024 };
  return <label className="flex min-w-0 flex-col gap-1.5">
    <span className="text-body">{label}</span>
    <InputGroup>
      <InputGroupInput type="number" inputMode="numeric" step={1} min={min} max={max} required aria-label={label}
        aria-describedby={hint} aria-invalid={invalid} value={Number.isFinite(value) ? value : ""} onChange={event => onChange(event.target.valueAsNumber)} />
      <InputGroupAddon align="inline-end"><InputGroupText>{t(`diagnostics.background.${unit}`)}</InputGroupText></InputGroupAddon>
    </InputGroup>
    <span id={hint} role={invalid ? "alert" : undefined} className={invalid ? "text-label text-fg-danger" : "text-label text-fg-muted"}>
      {invalid ? t("diagnostics.background.invalidRange", range)
        : unit === "mib" ? t("diagnostics.background.capacityRange", range) : t("diagnostics.background.minuteRange", range)}
    </span>
  </label>;
}

export default function BackgroundDebugSettings({ policy, onSaved }: {
  policy: BackgroundDebugState | null; onSaved: (policy: BackgroundDebugState) => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tc } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [draft, setDraft] = useState<BackgroundDebugPolicy | null>(null);
  const [submitted, setSubmitted] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  function configure() {
    if (!policy) return;
    setDraft(withEnabled(policy, true));
    setSubmitted(false);
    setError(null);
  }
  async function apply(next: BackgroundDebugPolicy) {
    if (saving) return;
    setSaving(true);
    setError(null);
    try {
      onSaved(await api.saveBackgroundDebugPolicy(next));
      setDraft(null);
    } catch (e) {
      setError(e);
    } finally {
      setSaving(false);
    }
  }
  function disable() {
    if (!policy) return;
    void apply(withEnabled(policy, false));
  }
  function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!draft || !policy) return;
    setSubmitted(true);
    const limits = policy.limits;
    if (!withinLimit(draft.retention_minutes, limits.min_retention_minutes, limits.max_retention_minutes)
      || !withinLimit(draft.server_max_mib, limits.min_capacity_mib, limits.max_server_mib)
      || !withinLimit(draft.agent_max_mib, limits.min_capacity_mib, limits.max_agent_mib)) return;
    void apply(draft);
  }
  const status = !policy ? tc("consoleExtension.loading") : t(policy.enabled ? "diagnostics.background.enabled" : "diagnostics.background.disabled");
  return <Card id="background-debug-settings" className="border border-border">
    <CardHeader>
      <CardTitle>{t("diagnostics.background.title")}</CardTitle>
      <CardAction className="flex items-center gap-2">
        <span className="text-label text-fg-muted">{status}</span>
        {policy && <Switch label={t("diagnostics.background.title")} labelVisibility="sr-only" className="p-0" checked={policy.enabled}
          disabled={!isAdmin || saving} onCheckedChange={next => { if (next) configure(); else disable(); }} />}
      </CardAction>
    </CardHeader>
    <CardContent>
      <div className="text-body text-fg-muted">{t("diagnostics.background.description")}</div>
      {policy?.enabled && <div aria-live="polite" className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 text-label text-fg-muted">
        <span>{t("diagnostics.background.summary", { minutes: policy.retention_minutes, server: policy.server_max_mib, agent: policy.agent_max_mib })}</span>
        {isAdmin && <Button type="button" size="sm" variant="ghost" onClick={configure} disabled={saving}>{t("diagnostics.background.edit")}</Button>}
      </div>}
      {policy?.local_apply_failed && <Notice tone="warning" title={t("diagnostics.background.localApplyFailed")} />}
      {!!error && !draft && <Notice tone="danger" title={apiErrorText(tc, error)} />}
    </CardContent>
    <Dialog open={!!draft} onOpenChange={next => { if (!saving && !next) { setDraft(null); setError(null); } }}>
      {draft && policy && <DialogContent size="lg" closeButtonLabel={tc("actions.close")} closeButtonDisabled={saving}
        className="flex max-h-[calc(100dvh-32px)] w-[min(520px,calc(100vw-32px))] max-w-[calc(100vw-32px)] flex-col">
        <DialogHeader className="shrink-0 pe-5">
          <DialogTitle>{t(policy.enabled ? "diagnostics.background.editTitle" : "diagnostics.background.enableTitle")}</DialogTitle>
          <DialogDescription>{t("diagnostics.background.saveEffect")}</DialogDescription>
        </DialogHeader>
        <form noValidate onSubmit={save} className="flex min-h-0 flex-col">
          <fieldset disabled={saving} className="m-0 flex min-h-0 min-w-0 flex-col gap-4 overflow-y-auto overscroll-contain border-0 px-1 py-1">
            <Quantity label={t("diagnostics.background.retention")} unit="minutes" min={policy.limits.min_retention_minutes} max={policy.limits.max_retention_minutes}
              value={draft.retention_minutes} submitted={submitted} onChange={retention_minutes => setDraft({ ...draft, retention_minutes })} />
            <fieldset className="m-0 min-w-0 border-0 p-0">
              <legend className="mb-2 text-body font-medium">{t("diagnostics.background.capacity")}</legend>
              <div className="grid min-w-0 grid-cols-2 gap-3">
                <Quantity label={t("diagnostics.background.server")} unit="mib" min={policy.limits.min_capacity_mib} max={policy.limits.max_server_mib}
                  value={draft.server_max_mib} submitted={submitted} onChange={server_max_mib => setDraft({ ...draft, server_max_mib })} />
                <Quantity label={t("diagnostics.background.agent")} unit="mib" min={policy.limits.min_capacity_mib} max={policy.limits.max_agent_mib}
                  value={draft.agent_max_mib} submitted={submitted} onChange={agent_max_mib => setDraft({ ...draft, agent_max_mib })} />
              </div>
              <p className="mb-0 mt-2 text-label text-fg-muted">{t("diagnostics.background.rotate")}</p>
            </fieldset>
            {!!error && <Notice tone="danger" title={apiErrorText(tc, error)} />}
          </fieldset>
          <DialogFooter className="shrink-0">
            <Button type="button" variant="secondary" disabled={saving} onClick={() => { setDraft(null); setError(null); }}>{tc("actions.cancel")}</Button>
            <Button type="submit" loading={saving} disabled={saving}>{t(policy.enabled ? "diagnostics.background.save" : "diagnostics.background.enable")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>}
    </Dialog>
  </Card>;
}
