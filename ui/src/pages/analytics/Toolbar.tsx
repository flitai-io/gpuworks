import type { ReactNode } from "react";
import InformationCircle from "@hugeicons/core-free-icons/InformationCircleIcon";
import { useTranslation } from "react-i18next";
import type { Granularity } from "../../analyticsApi";
import { Button } from "../../components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "../../components/ui/popover";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { DateTimeRange } from "../../ui-kit/DateTimeRange";
import { Segmented } from "../../ui-kit/Segmented";
import { Field } from "./Panel";
import SearchSelect from "../../ui-kit/SearchSelect";
import { QUICK_KEYS, type QuickKey, zoneClock } from "./zoned";

const InfoIcon = createHugeIcon(InformationCircle);

export interface DeploymentOption {
  id: number;
  name: string;
}

interface Props {
  range: QuickKey | "custom";
  from: number;
  to: number;
  tz: string;
  granularity: Granularity;
  hourAllowed: boolean;
  /** How long the statistics are kept, shown on hovering the mark beside the picker. */
  retention: ReactNode;
  deployments: DeploymentOption[];
  deployment?: number;
  deploymentDisabled: boolean;
  exportDisabled: boolean;
  onQuick: (key: QuickKey) => void;
  onCustom: (from: number, to: number) => void;
  onGranularity: (g: Granularity) => void;
  onDeployment: (id?: number) => void;
  onExport: () => void;
  onRefresh: () => void;
}

// Toolbar is the filter strip every tab shares: quick ranges or a custom one,
// the granularity, the deployment, and the export of the table on screen.
export default function Toolbar(p: Props) {
  const { t } = useTranslation("analytics");
  const shown = { from: p.from, to: p.to };
  const deployment = (
    <SearchSelect
      clearable
      className="w-52"
      aria-label={t("toolbar.deployment")}
      placeholder={t("toolbar.allDeployments")}
      disabled={p.deploymentDisabled}
      value={p.deployment === undefined ? undefined : String(p.deployment)}
      options={p.deployments.map((d) => ({ value: String(d.id), label: d.name }))}
      onChange={(id) => p.onDeployment(id === undefined ? undefined : Number(id))}
    />
  );
  return (
    <section aria-label={t("toolbar.ariaLabel")} className="analytics-toolbar flex w-full flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <div role="group" aria-label={t("toolbar.quickRanges")} className="flex flex-wrap items-center gap-2">
          {QUICK_KEYS.map((key) => (
            <Button key={key} variant={p.range === key ? "primary" : "tertiary"} aria-pressed={p.range === key} onClick={() => p.onQuick(key)}>
              {t(`toolbar.ranges.${key}`)}
            </Button>
          ))}
        </div>
        <Field label={t("toolbar.custom")}>
          <DateTimeRange
            precision="minute"
            label={t("toolbar.custom")}
            className={p.range === "custom" ? "[&_[data-slot=button-background]]:border-brand" : undefined}
            value={shown}
            startFrom={shown}
            clock={zoneClock(p.tz)}
            onChange={({ from, to }) => p.onCustom(from, to)}
          />
          {/* Not a HelpTip: the text holds a link, so it stays open under the pointer and takes the focus. */}
          <Popover trigger="hover">
            <PopoverTrigger render={<button type="button" aria-label={t("toolbar.retention")} className="inline-flex size-4 cursor-help items-center justify-center rounded-full text-fg-subtle hover:text-fg-default"><InfoIcon size={14} aria-hidden="true" /></button>} />
            <PopoverContent className="max-w-80">{p.retention}</PopoverContent>
          </Popover>
        </Field>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
        <Field label={t("toolbar.granularity")}>
          <Segmented
            label={t("toolbar.granularity")}
            value={p.granularity}
            onChange={(v) => p.onGranularity(v as Granularity)}
            options={[
              { value: "hour", label: t("toolbar.hour"), disabled: !p.hourAllowed },
              { value: "day", label: t("toolbar.day") },
            ]}
          />
        </Field>
        <Field label={t("toolbar.deployment")}>
          {p.deploymentDisabled
            ? <Tooltip content={t("toolbar.deploymentNotForGpu")}><span tabIndex={0}>{deployment}</span></Tooltip>
            : deployment}
        </Field>
        <div className="ml-auto flex items-center gap-2">
          <Button variant="tertiary" iconOnly onClick={p.onRefresh} aria-label={t("toolbar.refresh")}><ConsoleIcon.refresh aria-hidden="true" /></Button>
          <Button leadingIcon={ConsoleIcon.download} disabled={p.exportDisabled} onClick={p.onExport}>{t("toolbar.export")}</Button>
        </div>
      </div>
    </section>
  );
}
