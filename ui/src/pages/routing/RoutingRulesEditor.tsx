import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type { RoutingDictionary, RoutingPresetName, RoutingRules, RoutingSlowReplica, RoutingSlowStart } from "../../api";
import { Switch } from "../../components/ui/switch";
import { HelpTip } from "../../ui-kit/HelpTip";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Segmented } from "../../ui-kit/Segmented";

/**
 * The slow start and slow replica rules as inputs. Bounds, defaults and the
 * presets' values are the server's (RoutingDictionary): choosing a preset
 * takes its values from there, and the server writes a preset's values out
 * again when it saves. With follow, each rule can instead follow the
 * platform's, shown and not editable.
 */
export interface RulesFollow {
  slowStart: boolean;
  slowReplica: boolean;
  onChange: (rule: "slowStart" | "slowReplica", follow: boolean) => void;
}

export default function RoutingRulesEditor({ value, onChange, dictionary, follow, slowReplicaPreview, disabled }: {
  value: RoutingRules;
  onChange: (next: RoutingRules) => void;
  dictionary: RoutingDictionary;
  follow?: RulesFollow;
  slowReplicaPreview?: ReactNode;
  disabled?: boolean;
}) {
  const { t } = useTranslation("routing");
  const ss = value.slow_start;
  const sr = value.slow_replica;
  const setSlowStart = (patch: Partial<RoutingSlowStart>) => onChange({ ...value, slow_start: { ...ss, ...patch } });
  const setSlowReplica = (patch: Partial<RoutingSlowReplica>) => onChange({ ...value, slow_replica: { ...sr, ...patch } });
  const ssLocked = disabled || Boolean(follow?.slowStart);
  const srLocked = disabled || Boolean(follow?.slowReplica);
  const pickPreset = (preset: string) => {
    const values = dictionary.presets.find((p) => p.value === preset);
    setSlowReplica(values ? { preset: values.value, threshold: values.threshold, keep_percent: values.keep_percent } : { preset: preset as RoutingPresetName });
  };
  const presetOptions = [...dictionary.presets.map((p) => p.value), "custom" as const].map((p) => ({ value: p, label: t(`preset.${p}`) }));

  return (
    <div className="flex flex-col gap-6">
      <section className="flex flex-col gap-3" aria-label={t("editor.slowStart")}>
        <RuleHeader title={t("editor.slowStart")} help={t("editor.slowStartHelp")} enabled={ss.enabled} locked={ssLocked}
          onEnabled={(enabled) => setSlowStart({ enabled })} follow={follow ? { on: follow.slowStart, set: (on) => follow.onChange("slowStart", on), disabled } : undefined} />
        <div className="flex flex-wrap items-start gap-6">
          <div className="flex flex-col gap-3">
            <Field label={t("editor.window")}>
              <NumberInput className="w-28" aria-label={t("editor.window")} value={ss.window_seconds} min={dictionary.window_seconds.min} max={dictionary.window_seconds.max}
                step={10} disabled={ssLocked} onChange={(v) => v != null && setSlowStart({ window_seconds: v })} />
            </Field>
            <Field label={t("editor.initial")}>
              <NumberInput className="w-28" aria-label={t("editor.initial")} value={ss.initial_concurrency} min={dictionary.initial_concurrency.min}
                max={dictionary.initial_concurrency.max} disabled={ssLocked} onChange={(v) => v != null && setSlowStart({ initial_concurrency: v })} />
            </Field>
          </div>
          <RampChart rule={ss} />
        </div>
        <p className="m-0 text-body">{ss.enabled ? t("editor.slowStartSentence", { window: ss.window_seconds, initial: ss.initial_concurrency }) : t("editor.slowStartOff")}</p>
      </section>
      <section className="flex flex-col gap-3" aria-label={t("editor.slowReplica")}>
        <RuleHeader title={t("editor.slowReplica")} help={t("editor.slowReplicaHelp")} enabled={sr.enabled} locked={srLocked}
          onEnabled={(enabled) => setSlowReplica({ enabled })} follow={follow ? { on: follow.slowReplica, set: (on) => follow.onChange("slowReplica", on), disabled } : undefined} />
        <div className={srLocked ? "pointer-events-none opacity-60" : undefined}>
          <Segmented label={t("editor.slowReplica")} value={sr.preset} onChange={pickPreset} options={presetOptions} />
        </div>
        {sr.preset === "custom" && (
          <div className="flex flex-wrap gap-6">
            <Field label={t("editor.threshold")}>
              <NumberInput className="w-28" aria-label={t("editor.threshold")} value={sr.threshold} min={dictionary.threshold.min} max={dictionary.threshold.max}
                step={0.1} precision={1} disabled={srLocked} onChange={(v) => v != null && setSlowReplica({ threshold: v })} />
            </Field>
            <Field label={t("editor.keep")}>
              <NumberInput className="w-28" aria-label={t("editor.keep")} value={sr.keep_percent} min={dictionary.keep_percent.min} max={dictionary.keep_percent.max}
                step={5} disabled={srLocked} onChange={(v) => v != null && setSlowReplica({ keep_percent: v })} />
            </Field>
          </div>
        )}
        <div className="flex flex-wrap items-start gap-6">
          <KeepChart rule={sr} thresholdMax={dictionary.threshold.max} />
          {slowReplicaPreview && <div className="min-w-64 flex-1">{slowReplicaPreview}</div>}
        </div>
        <p className="m-0 text-body">
          {sr.enabled ? t("editor.slowReplicaSentence", { threshold: sr.threshold, keep: sr.keep_percent, recovery: dictionary.recovery_seconds }) : t("editor.slowReplicaOff")}
        </p>
      </section>
    </div>
  );
}

function RuleHeader({ title, help, enabled, locked, onEnabled, follow }: {
  title: string; help: string; enabled: boolean; locked: boolean; onEnabled: (on: boolean) => void;
  follow?: { on: boolean; set: (on: boolean) => void; disabled?: boolean };
}) {
  const { t } = useTranslation("routing");
  return (
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h4 className="m-0 inline-flex items-center gap-1 text-body font-semibold">{title}<HelpTip content={help} label={title} /></h4>
      <div className="flex items-center gap-4">
        {follow && <Switch label={t("editor.follow")} checked={follow.on} disabled={follow.disabled} onCheckedChange={follow.set} />}
        <Switch label={t("editor.enabled")} checked={enabled} disabled={locked} onCheckedChange={onEnabled} />
      </div>
    </div>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <label className="flex items-center gap-3 text-body">
      <span className="min-w-36">{label}</span>
      {children}
    </label>
  );
}

// RampChart draws a slow start: the cap rising from the start over the
// window, then flat at the run slots. A sketch, so it names no numbers but
// the window.
function RampChart({ rule }: { rule: RoutingSlowStart }) {
  const { t } = useTranslation("routing");
  const ramp = rule.enabled ? "40,130 220,20 300,20" : "40,20 300,20";
  return (
    <figure className="m-0 flex flex-col gap-1">
      <figcaption className="text-body text-fg-muted">{t("editor.chartRamp")}</figcaption>
      <svg viewBox="0 0 310 160" role="img" aria-label={t("editor.chartRamp")} className="h-auto w-72 text-fg-muted">
        <line x1="40" y1="140" x2="300" y2="140" stroke="currentColor" strokeWidth="1" />
        <line x1="40" y1="12" x2="40" y2="140" stroke="currentColor" strokeWidth="1" />
        <text x="34" y="24" fontSize="11" textAnchor="end" fill="currentColor">{t("editor.chartRampSlots")}</text>
        {rule.enabled && <text x="34" y="133" fontSize="11" textAnchor="end" fill="currentColor">{t("editor.chartRampStart")}</text>}
        <polyline points={ramp} fill="none" stroke="currentColor" strokeWidth="3" className="text-fg-brand" />
        <text x="40" y="155" fontSize="11" fill="currentColor">{t("editor.chartRampReady")}</text>
        {rule.enabled && <text x="220" y="155" fontSize="11" textAnchor="middle" fill="currentColor">{t("editor.chartRampEnd", { window: rule.window_seconds })}</text>}
      </svg>
    </figure>
  );
}

// KeepChart draws a slow replica rule: the full share up to the threshold,
// the kept share past it.
function KeepChart({ rule, thresholdMax }: { rule: RoutingSlowReplica; thresholdMax: number }) {
  const { t } = useTranslation("routing");
  const x = (ratio: number) => 40 + ((ratio - 1) / (thresholdMax - 1)) * 260;
  const y = 140 - (rule.keep_percent / 100) * 120;
  const tx = x(Math.min(rule.threshold, thresholdMax));
  const line = rule.enabled ? `40,20 ${tx},20 ${tx},${y} 300,${y}` : "40,20 300,20";
  return (
    <figure className="m-0 flex flex-col gap-1">
      <figcaption className="text-body text-fg-muted">{t("editor.chartKeep")}</figcaption>
      <svg viewBox="0 0 310 160" role="img" aria-label={t("editor.chartKeep")} className="h-auto w-72 text-fg-muted">
        <line x1="40" y1="140" x2="300" y2="140" stroke="currentColor" strokeWidth="1" />
        <line x1="40" y1="12" x2="40" y2="140" stroke="currentColor" strokeWidth="1" />
        <text x="34" y="24" fontSize="11" textAnchor="end" fill="currentColor">{t("editor.chartKeepFull")}</text>
        {rule.enabled && <text x="34" y={y + 4} fontSize="11" textAnchor="end" fill="currentColor">{rule.keep_percent}%</text>}
        <polyline points={line} fill="none" stroke="currentColor" strokeWidth="3" className="text-fg-warning" />
        <text x="40" y="155" fontSize="11" fill="currentColor">1×</text>
        {rule.enabled && <text x={tx} y="155" fontSize="11" textAnchor="middle" fill="currentColor">{rule.threshold}×</text>}
        <text x="300" y="155" fontSize="11" textAnchor="end" fill="currentColor">{thresholdMax}×</text>
      </svg>
    </figure>
  );
}
