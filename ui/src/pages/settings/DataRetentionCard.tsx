import { confirm, message } from "../../ui-kit/feedback";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Notice } from "../../ui-kit/Notice";
import { Switch } from "../../ui-kit/Switch";
import { Skeleton } from "../../components/ui/skeleton";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Combobox, ComboboxInput, ComboboxContent, ComboboxList, ComboboxItem } from "../../components/ui/combobox";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type DataRetention, type DataRetentionStatus, type DataRetentionStore, type DataRetentionView } from "../../api";
import { apiErrorText } from "../../apiError";
import { formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import SettingsSection from "./SettingsSection";


export const DATA_RETENTION_ANCHOR = "data-retention";

type NumericField = Exclude<keyof DataRetention, "quality" | "gpu" | "gpu_time" | "time_zone">;

/** The groups the page shows, each with the numeric values it edits and the stores it reports. */
const GROUPS: { key: string; fields: NumericField[]; stores: DataRetentionStore["kind"][] }[] = [
  { key: "metrics", fields: ["metrics_hours"], stores: ["metrics"] },
  { key: "logs", fields: ["logs_hours"], stores: ["logs"] },
  { key: "requests", fields: ["request_log_days", "request_log_max_mb"], stores: ["requests"] },
  { key: "usage", fields: ["usage_hourly_days", "usage_daily_days"], stores: ["usage"] },
  { key: "stats", fields: ["stats_hourly_days", "stats_daily_days"], stores: ["quality", "gpu", "gpu_time", "scheduling"] },
];

const SWITCHES: { field: "quality" | "gpu" | "gpu_time"; store: DataRetentionStore["kind"] }[] = [
  { field: "quality", store: "quality" },
  { field: "gpu", store: "gpu" },
  { field: "gpu_time", store: "gpu_time" },
];

function unitOf(field: NumericField): "hours" | "days" | "mb" {
  if (field.endsWith("_hours")) return "hours";
  if (field.endsWith("_mb")) return "mb";
  return "days";
}

/** shortened lists the values a draft keeps for less time (or less space) than the saved setting. */
export function shortened(saved: DataRetention, draft: DataRetention): NumericField[] {
  return (Object.keys(saved) as (keyof DataRetention)[]).filter(
    (k): k is NumericField => typeof saved[k] === "number" && (draft[k] as number) < (saved[k] as number),
  );
}

function timeZones(current: string[]): string[] {
  const all = (Intl as unknown as { supportedValuesOf?: (key: string) => string[] }).supportedValuesOf?.("timeZone") ?? [];
  return Array.from(new Set([...current.filter(Boolean), "UTC", ...all]));
}

// DataRetentionCard edits how long every kind of data is kept, and shows
// what each store holds now. The PUT replaces the whole setting; the server
// applies it at once and clears what a shorter retention no longer keeps in
// the background.
export default function DataRetentionCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [view, setView] = useState<DataRetentionView | null>(null);
  const [draft, setDraft] = useState<DataRetention | null>(null);
  const [status, setStatus] = useState<DataRetentionStatus | null>(null);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);

  const loadStatus = useCallback(() => {
    api.dataRetentionStatus().then(setStatus).catch(() => setStatus(null));
  }, []);
  useEffect(() => {
    api.dataRetention()
      .then((v) => {
        setView(v);
        setDraft(v.value);
        setLoadError("");
      })
      .catch((error) => setLoadError(apiErrorText(tCommon, error)));
    loadStatus();
  }, [tCommon, loadStatus]);

  const zones = useMemo(() => timeZones([view?.value.time_zone ?? "", view?.server_time_zone ?? ""]), [view]);
  const invalid = useMemo(() => {
    if (!draft || !view) return [] as NumericField[];
    return GROUPS.flatMap((g) => g.fields).filter((f) => {
      const limit = view.limits[f];
      const value = draft[f];
      return limit == null || value == null || !Number.isInteger(value) || value < limit.min || value > limit.max;
    });
  }, [draft, view]);
  const dirty = !!view && !!draft && JSON.stringify(view.value) !== JSON.stringify(draft);

  const store = (kind: DataRetentionStore["kind"]) => status?.stores.find((s) => s.kind === kind);

  const submit = async (value: DataRetention) => {
    setSaving(true);
    try {
      const next = await api.putDataRetention(value);
      setView(next);
      setDraft(next.value);
      message.success(t("dataRetention.saved"));
      loadStatus();
    } catch (error) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };
  const save = () => {
    if (!view || !draft || invalid.length > 0) return;
    const less = shortened(view.value, draft);
    if (less.length === 0) {
      void submit(draft);
      return;
    }
    confirm({
      title: t("dataRetention.shrinkTitle"),
      content: t("dataRetention.shrinkBody", { fields: less.map((f) => t(`dataRetention.fields.${f}`)).join(t("dataRetention.listSeparator")) }),
      okText: t("dataRetention.shrinkOk"),
      okButtonProps: { danger: true },
      cancelText: t("common.cancel"),
      onOk: () => submit(draft),
    });
  };

  const field = (f: NumericField) => {
    const limit = view?.limits[f];
    const bad = invalid.includes(f);
    return (
      <div key={f} className="mb-3 flex min-w-[220px] flex-col gap-1.5">
        <label className="text-body" htmlFor={`retention-${f}`}>{t(`dataRetention.fields.${f}`)}</label>
        <NumberInput aria-invalid={bad}
          id={`retention-${f}`}
          min={limit?.min}
          max={limit?.max}
          precision={0}
          value={draft?.[f]}
          onChange={(v) => draft && setDraft({ ...draft, [f]: v == null ? (null as unknown as number) : Number(v) })}
          unit={t(`dataRetention.unit.${unitOf(f)}`)}
          style={{ width: 180 }}
        />
        {limit && <span className="text-label text-fg-muted">{t(`dataRetention.range.${unitOf(f)}`, { min: limit.min, max: limit.max })}</span>}
      </div>
    );
  };

  const holding = (s?: DataRetentionStore) => {
    if (!s) return null;
    const parts: string[] = [];
    if (s.file_bytes != null) parts.push(t("dataRetention.fileSize", { file: s.file, size: formatBytes(s.file_bytes) }));
    if (s.hourly_rows != null) parts.push(t("dataRetention.rows", { hourly: s.hourly_rows.toLocaleString(), daily: (s.daily_rows ?? 0).toLocaleString() }));
    if (s.earliest_ms) parts.push(t("dataRetention.earliest", { time: formatTime(new Date(s.earliest_ms).toISOString()) }));
    return <span className="text-fg-muted" style={{ fontSize: 12 }}>{parts.join(" · ")}</span>;
  };

  return (
    <SettingsSection
      id={DATA_RETENTION_ANCHOR}
      title={t("dataRetention.title")}
      extra={
        <div className="flex items-center gap-2">
          <Button disabled={!dirty || saving} onClick={() => view && setDraft(view.value)}>{t("dataRetention.reset")}</Button>
          <Button loading={saving} disabled={!dirty || invalid.length > 0} onClick={save}>{t("common.save")}</Button>
        </div>
      }
    >
      <div className="flex flex-col gap-3" style={{ width: "100%" }}>
        <span className="text-fg-muted">{t("dataRetention.description")}</span>
        {loadError && <Notice tone="danger" title={loadError} />}
        {!draft && !loadError && <Skeleton className="w-full h-48" />}
        {draft && (
          <>
            <Notice tone="info" title={t("dataRetention.configNote")} />
            {GROUPS.map((g) => (
              <SettingsSection key={g.key} group title={
                <div className="flex items-center gap-2">
                  {t(`dataRetention.groups.${g.key}.title`)}
                  {g.key === "usage" && <Badge status="info">{t("dataRetention.billing")}</Badge>}
                </div>
              }>
                <p className="text-fg-muted" style={{ marginBottom: 8 }}>{t(`dataRetention.groups.${g.key}.description`)}</p>

                <div className="flex items-start flex-wrap gap-6">{g.fields.map(field)}</div>

                {g.key === "stats" ? (
                  <div className="flex flex-col gap-2" style={{ width: "100%" }}>
                    {SWITCHES.map(({ field: f, store: kind }) => (
                      <div className="flex items-center flex-wrap gap-3" key={f}>
                        <Switch checked={draft[f]} onCheckedChange={(on) => setDraft({ ...draft, [f]: on })}
                          label={t(`dataRetention.switches.${f}`)} />
                        {holding(store(kind))}
                      </div>
                    ))}
                    {/* The scheduling activity is always counted: no switch. */}
                    <div className="flex items-center flex-wrap gap-3">
                      <span>{t("dataRetention.alwaysOn.scheduling")}</span>
                      {holding(store("scheduling"))}
                    </div>
                  </div>
                ) : (
                  g.stores.map((kind) => <div key={kind}>{holding(store(kind))}</div>)
                )}
                {g.key === "requests" && <span className="text-fg-muted" style={{ display: "block", fontSize: 12, marginTop: 4 }}>{t("dataRetention.requestsNote")}</span>}
              </SettingsSection>
            ))}
            <SettingsSection group title={t("dataRetention.groups.zone.title")}>
              <p className="text-fg-muted" style={{ marginBottom: 8 }}>{t("dataRetention.groups.zone.description")}</p>
              <div className="w-80 max-w-full">
                <Combobox autoHighlight items={zones} value={draft.time_zone} onValueChange={(zone) => {
                  if (zone !== null) setDraft({ ...draft, time_zone: zone });
                }} itemToStringLabel={(zone) => zone === view?.server_time_zone ? t("dataRetention.serverZone", { zone }) : zone}>
                  <ComboboxInput onKeyDown={event => { keepChoiceOnEscape(event); selectOnTab(event); }} aria-label={t("dataRetention.groups.zone.title")}
                    triggerAriaLabel={t("dataRetention.groups.zone.title")} onFocus={(event) => event.currentTarget.select()} />
                  <ComboboxContent><ComboboxList>{(zone: string) =>
                    <ComboboxItem key={zone} value={zone}>{zone === view?.server_time_zone ? t("dataRetention.serverZone", { zone }) : zone}</ComboboxItem>
                  }</ComboboxList></ComboboxContent>
                </Combobox>
              </div>
            </SettingsSection>
            {status && (status.retain.error || status.rollup.error || status.usage_flush.error) && (
              <Notice tone="warning" title={t("dataRetention.passFailed")}>{[status.retain.error, status.rollup.error, status.usage_flush.error].filter(Boolean).join("; ")}</Notice>
            )}
            {status && status.retain.at_ms > 0 && (
              <span className="text-fg-muted" style={{ fontSize: 12 }}>{t("dataRetention.lastRetain", { time: formatTime(new Date(status.retain.at_ms).toISOString()) })}</span>
            )}
          </>
        )}
      </div>
    </SettingsSection>
  );
}
