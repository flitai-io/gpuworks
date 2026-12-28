import { useState } from "react";
import { OptionSelect } from "../ui-kit/OptionSelect";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { RANGE_KEYS, RANGE_MS, type AbsoluteWindow, type RangeKey } from "./logsPageRange";
import { DateTimeRange } from "../ui-kit/DateTimeRange";

interface Props {
  range: RangeKey;
  window: AbsoluteWindow | null;
  onPreset: (range: RangeKey) => void;
  onWindow: (window: AbsoluteWindow) => void;
}

// The window in view is where the picker opens; "all" has no start, so it opens at the last day.
function startFrom(range: RangeKey): AbsoluteWindow {
  const now = Date.now();
  return { from: now - (range === "custom" || range === "all" ? RANGE_MS["24h"] : RANGE_MS[range]), to: now };
}

// LogsRangeControl is the log console's time-range control: the presets,
// plus 自定义 opening an absolute start/end picker. Picking 自定义 only
// opens the picker; the query keeps its current window until both ends
// are confirmed there, and closing it unconfirmed goes back to the preset. A deep link's from/to arrives as the same custom
// window, so it shows in the picker and can be adjusted.
export default function LogsRangeControl({ range, window, onPreset, onWindow }: Props) {
  const { t } = useTranslation("logs");
  const [drafting, setDrafting] = useState(false);
  const custom = range === "custom";
  return (
    <span className="inline-flex flex-wrap items-center gap-2">
      <OptionSelect
        data-testid="range-select"
        aria-label={t("search.rangeLabel")}
        style={{ minWidth: 130 }}
        value={drafting ? "custom" : range}
        onChange={(next) => {
          setDrafting(next === "custom" && !custom);
          if (next !== "custom") onPreset(next as RangeKey);
        }}
        options={[...RANGE_KEYS, "custom" as const].map((r) => ({ value: r, label: t(`range.${r}`) }))}
      />
      {(drafting || custom) && (
        <DateTimeRange
          label={t("range.custom")}
          value={custom ? window : null}
          startFrom={startFrom(range)}
          defaultOpen={drafting}
          onDismiss={() => setDrafting(false)}
          limits={() => ({ max: dayjs().endOf("day").valueOf() })}
          onChange={(next) => {
            setDrafting(false);
            onWindow(next);
          }}
        />
      )}
    </span>
  );
}
