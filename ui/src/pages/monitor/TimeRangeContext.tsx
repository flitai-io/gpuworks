import { createContext, useContext, useMemo, type ReactNode } from "react";
import { useSearchParams } from "react-router-dom";
import { Switch } from "../../ui-kit/Switch";
import { Tooltip } from "../../components/ui/tooltip";
import { useTranslation } from "react-i18next";
import type { MonitorRange } from "../../api";
import { MONITOR_PRESETS, customRange, isPreset, pickedBounds, rangeBounds, type MonitorPreset } from "../../monitorRange";
import { DateTimeRange } from "../../ui-kit/DateTimeRange";
import { Segmented } from "../../ui-kit/Segmented";
import { formatTime } from "../../i18n/datetime";

// The monitor pages share one time range + "follow latest" toggle, carried in
// the URL (?range=&follow=, or ?from=&to= for a range the operator picked) so
// a link or a refresh keeps the same view (plan §1: "共享 URL 承载的时间范围...与'跟随最新'开关").
export const RANGE_OPTIONS: MonitorPreset[] = MONITOR_PRESETS;
const DEFAULT_RANGE: MonitorPreset = "1h";
// The server keeps raw samples at most 30 days (data retention bounds).
const PICK_BACK_DAYS = 30;

interface TimeRangeState {
  range: MonitorRange;
  /** picked is the window of a range the operator picked, null for a preset. */
  picked: { from: number; to: number } | null;
  /** follow polls for new data; a picked range never does. */
  follow: boolean;
  setRange: (range: MonitorPreset) => void;
  setPicked: (from: number, to: number) => void;
  setFollow: (follow: boolean) => void;
}

const TimeRangeCtx = createContext<TimeRangeState | null>(null);

export function TimeRangeProvider({ children }: { children: ReactNode }) {
  const [searchParams, setSearchParams] = useSearchParams();
  const rangeParam = searchParams.get("range");
  const followParam = searchParams.get("follow");
  const pickedParam = pickedBounds(`${searchParams.get("from") ?? ""}~${searchParams.get("to") ?? ""}`);
  const range: MonitorRange = pickedParam
    ? customRange(pickedParam.from, pickedParam.to)
    : isPreset(rangeParam) ? rangeParam : DEFAULT_RANGE;
  // Refreshing is opt-in; explicit links keep their chosen follow setting.
  // A picked range is in the past and has nothing to follow.
  const follow = !pickedParam && (followParam === "1" || followParam === "true");

  const setRange = (next: MonitorPreset) => {
    const params = new URLSearchParams(searchParams);
    params.set("range", next);
    params.delete("from");
    params.delete("to");
    setSearchParams(params, { replace: true });
  };
  const setPicked = (from: number, to: number) => {
    const params = new URLSearchParams(searchParams);
    params.delete("range");
    params.set("from", String(Math.round(from)));
    params.set("to", String(Math.round(to)));
    setSearchParams(params, { replace: true });
  };
  const setFollow = (next: boolean) => {
    const params = new URLSearchParams(searchParams);
    params.set("follow", next ? "1" : "0");
    setSearchParams(params, { replace: true });
  };

  const value = useMemo(
    () => ({ range, picked: pickedParam, follow, setRange, setPicked, setFollow }),
    [range, follow, searchParams],
  );
  return <TimeRangeCtx.Provider value={value}>{children}</TimeRangeCtx.Provider>;
}

export function useTimeRange(): TimeRangeState {
  const ctx = useContext(TimeRangeCtx);
  if (!ctx) throw new Error("useTimeRange must be used within a TimeRangeProvider");
  return ctx;
}

/** pickableBounds is what can be picked: from the first day raw samples are kept until now. */
export function pickableBounds(now = Date.now()): { min: number; max: number } {
  const first = new Date(now);
  return { min: new Date(first.getFullYear(), first.getMonth(), first.getDate() - PICK_BACK_DAYS).getTime(), max: now };
}

// TimeRangeControl is the header widget: the presets, a picker for any other
// range within the raw retention, and the follow Switch, all writing straight
// through to the URL via useTimeRange. What a picked range covers is spelled
// out under the header (PickedRangeNote), keeping the header one row.
export default function TimeRangeControl() {
  const { t } = useTranslation("monitoring");
  const { range, picked, follow, setRange, setPicked, setFollow } = useTimeRange();
  const toggle = <Switch label={t("range.follow")} checked={follow} disabled={!!picked} onCheckedChange={setFollow} />;
  return (
    <div className="flex flex-wrap items-center gap-3">
      <Segmented
        label={t("requests.timeRange")}
        value={picked ? "custom" : range}
        onChange={(value) => {
          if (value !== "custom") setRange(value as MonitorPreset);
        }}
        options={[
          ...RANGE_OPTIONS.map((value) => ({ label: t(`range.${value}`), value })),
          ...(picked ? [{ label: t("range.custom"), value: "custom" }] : []),
        ]}
      />
      <DateTimeRange
        size="sm"
        precision="minute"
        label={t("range.pick")}
        value={picked}
        startFrom={rangeBounds(range)}
        limits={() => pickableBounds()}
        onChange={({ from, to }) => setPicked(from, to)}
      />
      {/* A disabled switch takes no focus, so its reason hangs on what holds it. */}
      {picked ? <Tooltip content={t("range.pickedNoFollow")}><span className="inline-flex" tabIndex={0}>{toggle}</span></Tooltip> : toggle}
    </div>
  );
}

// PickedRangeNote says which parts of the page follow a picked range and
// which stay current; nothing for a preset.
export function PickedRangeNote() {
  const { t } = useTranslation("monitoring");
  const { picked } = useTimeRange();
  if (!picked) return null;
  return (
    <span className="mb-2 block text-label text-fg-subtle">
      {t("range.pickedNote", { from: formatTime(new Date(picked.from).toISOString()), to: formatTime(new Date(picked.to).toISOString()) })}
    </span>
  );
}
