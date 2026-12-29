import { useState, type ComponentProps, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import type { GPU, GPUHealthField, GPUHealthGuide, ScheduleMessage } from "../api";
import { hostRequirement } from "../acceleratorMessages";
import { useIcon } from "../lib/icon-context";
import CopyButton from "./CopyButton";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "./ui/popover";
import { Tooltip } from "./ui/tooltip";

/**
 * The facts of one card the health column reads, as both the node view
 * (GPU) and the GPU list (PhysicalGPU) carry them. `schedulable` is the
 * server's verdict on whether work may go on the card; the rest says why.
 */
export type GPUHealthFacts = Pick<
  GPU,
  "schedulable" | "foreign_processes" | "ownership" | "runtime_refusal" | "health_status" | "health_code" | "health_message" | "health_evidence" | "health_guide"
>;

const knownCodes = new Set([
  "DRIVER_INIT_FAILED",
  "VENDOR_CLI_UNANSWERED",
  "GPU_PROBE_TIMEOUT",
  "INVENTORY_IDENTITY_INVALID",
  "INVENTORY_INCOMPLETE",
  "TELEMETRY_UNAVAILABLE",
  "RUNTIME_UNUSABLE",
  "MEMORY_REPAIR_PENDING",
  "PCIE_LINK_DEGRADED",
  "PCIE_ERRORS",
  "PCIE_FATAL_ERRORS",
  "NVLINK_DOWN",
  "MEMORY_UNCORRECTABLE_ERRORS",
  "MEMORY_REMAP_FAILED",
  "RESET_REQUIRED",
  "REBOOT_REQUIRED",
  "POWER_CYCLE_REQUIRED",
  "VENDOR_HEALTH_WARNING",
  "VENDOR_HEALTH_FAULT",
  "MEMORY_ERROR_HISTORY",
]);

/**
 * Whether this node owns the card, and so whether its health means
 * anything. Counting cards this node does not own as faults would send an
 * operator looking for a problem that is not there.
 */
export function gpuOwned(gpu: Pick<GPUHealthFacts, "ownership">): boolean {
  return !gpu.ownership;
}

/**
 * The card's level, as the server stored it. The server normalizes it on
 * the way in (accelerator.CardHealthLevel), so there is nothing to
 * interpret here — this reads a value rather than re-deriving a rule that
 * also lives in Go and in SQL.
 *
 * It explains a card; it does not decide whether work may go on it. That
 * is `gpu.schedulable`, which the server decided.
 */
export function gpuHealthStatus(gpu: Pick<GPUHealthFacts, "health_status" | "ownership">): "OK" | "Warning" | "Error" {
  switch (gpu.health_status?.trim().toLowerCase()) {
    case "warning":
    case "warn":
      return "Warning";
    case "ok":
      return "OK";
    case undefined:
    case "":
      // The server always states a level for a card it owns; a card this
      // node does not own has none, and is not faulty for lacking one.
      return "OK";
    default:
      return "Error";
  }
}

/**
 * Render the host facts behind a runtime admission refusal. The server's
 * structured params stay intact for future translations.
 */
export function gpuRuntimeRefusalText(t: TFunction, refusal?: ScheduleMessage): string {
  if (!refusal) return "";
  const params = refusal.params ?? {};
  const os = typeof params.os === "string" ? params.os : "";
  const arch = typeof params.arch === "string" ? params.arch : "";
  const runtime = typeof params.runtime === "string" ? params.runtime : "";
  const actual = [os && arch ? `${os}/${arch}` : os || arch, runtime].filter(Boolean).join(" · ");
  const key = refusal.code === "runtime_unreported" ? "runtimeRefusal.unreported" : "runtimeRefusal.unsupported";
  return t(key, { ns: "gpuHealth", ...params, required: hostRequirement(params), actual: actual || "—" });
}

export function gpuStateReason(t: TFunction, gpu: GPUHealthFacts & Partial<Pick<GPU, "index">>): string {
  const status = gpuHealthStatus(gpu);
  if (status !== "OK") return gpuHealthLabel(t, status, gpu.health_code);
  if (gpu.ownership) return t(`gpuHealth.ownership.${gpu.ownership}`);
  if (gpu.foreign_processes?.length) return t("gpuHealth.foreignUse.label");
  // Nothing wrong with the card, and still nothing to put on it.
  if ((gpu.index ?? 0) < 0) return t("gpuHealth.noDeviceIndex");
  if (gpu.runtime_refusal) return gpuRuntimeRefusalText(t, gpu.runtime_refusal);
  if (gpu.schedulable === false) return t("gpuHealth.schedulable.stopped");
  return "";
}

function findingText(t: TFunction, code: string, field: "label" | "summary" | "action"): string {
  return t(`gpuHealth.code.${code}.${field}`, { ns: ["common", "nodes"] });
}

export function gpuHealthLabel(t: TFunction, status: string, code?: string): string {
  if (code && knownCodes.has(code)) return findingText(t, code, "label");
  return t(`gpuHealth.status.${status}`);
}

const levelStatus = { OK: "success", Warning: "warning", Error: "danger" } as const;

/**
 * How much of a command is shown before it is collapsed. A runtime check's
 * command carries the script it runs, which is dozens of lines: shown in full
 * it buries the evidence underneath it, and the reader copies it rather than
 * reads it. Short commands — the vendor tool queries — are unaffected.
 */
const COMMAND_PREVIEW_LINES = 4;

/**
 * A command a person runs, with a copy button. A long one is collapsed to its
 * first lines, and what is copied is always the whole command: a truncated
 * command that looked complete would be pasted and fail.
 */
export function HealthCommand({ command }: { command: string }) {
  const { t } = useTranslation("common");
  const [expanded, setExpanded] = useState(false);
  const lines = command.split("\n");
  const long = lines.length > COMMAND_PREVIEW_LINES;
  const shown = long && !expanded ? lines.slice(0, COMMAND_PREVIEW_LINES).join("\n") : command;
  return (
    <div className="mt-0.5 flex items-start gap-1">
      <code className="min-w-0 flex-auto whitespace-pre-wrap rounded bg-surface-raised px-1.5 py-0.5 [overflow-wrap:anywhere]">
        {shown}
        {long && !expanded && "\n…"}
      </code>
      <div className="flex shrink-0 flex-col items-start">
        <CopyButton size="small" text={command} label={t("gpuHealth.copyCommand")} success={t("gpuHealth.copied")} />
        {long && (
          <Button variant="link" size="sm" onClick={() => setExpanded(!expanded)}>
            {expanded ? t("gpuHealth.collapseCommand") : t("gpuHealth.expandCommand", { count: lines.length })}
          </Button>
        )}
      </div>
    </div>
  );
}

/**
 * abnormalField marks the evidence values that triggered or contributed to a
 * finding: a "Yes" flag, a positive counter, or a recovery event that is
 * present. "[N/A]" means the card does not support the field.
 */
function abnormalField(field: GPUHealthField): boolean {
  const value = field.value.trim().toLowerCase();
  if (value === "yes") return true;
  if (/^\d+$/.test(value)) return Number(value) > 0 && !field.name.startsWith("NPU") && field.name !== "Chip";
  return field.name.startsWith("xid.") && value !== "" && value !== "[n/a]" && value !== "n/a" && value !== "no";
}

export function HealthEvidence({ fields }: { fields?: GPUHealthField[] }) {
  const { t } = useTranslation("common");
  if (!fields?.length) return null;
  return (
    <div className="mt-1 text-label" role="list">
      {fields.map((field, i) => field.name
        ? (
          <div key={`${field.name}-${i}`} role="listitem">
            <code className="rounded bg-surface-raised px-1.5 py-0.5">{field.name}</code>{" "}
            <span className={abnormalField(field) ? "font-medium" : undefined}>{field.value}</span>
            {abnormalField(field) && <span className="text-fg-warning">{` (${t("gpuHealth.abnormal")})`}</span>}
          </div>
        )
        : (
          <div key={`legacy-${i}`} role="listitem">
            <span className="text-fg-muted">{t("gpuHealth.legacyEvidence")}</span>{" "}
            <span>{field.value}</span>
          </div>
        ))}
    </div>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-0.5">
      <span className="font-medium text-fg-muted">{title}</span>
      <div>{children}</div>
    </div>
  );
}

/**
 * GPUHealthDetail explains a finding: what it is, what it does to scheduling,
 * what to do, where the evidence came from and how to recheck it. Shared by
 * the GPU list popover and the diagnostic report.
 */
export function GPUHealthDetail({ status, code, takesWork, runtimeRefusal, evidence, guide, extraAction, commandsOnly = false }: {
  status: "OK" | "Warning" | "Error";
  code?: string;
  takesWork?: boolean;
  runtimeRefusal?: ScheduleMessage;
  evidence?: GPUHealthField[];
  guide?: GPUHealthGuide;
  extraAction?: ReactNode;
  commandsOnly?: boolean;
}) {
  const { t } = useTranslation("common");
  const known = !!code && knownCodes.has(code);
  const action = known ? findingText(t, code, "action") : "";
  return (
    <div className={`flex flex-col gap-2 text-body text-fg-default ${commandsOnly ? "" : "max-w-[520px]"}`}>
      {!commandsOnly && <GPUHealthSummary status={status} code={code} takesWork={takesWork} runtimeRefusal={runtimeRefusal} />}
      {((action && !commandsOnly) || !!guide?.actions?.length || !!extraAction) && (
        <Section title={t("gpuHealth.action")}>
          {action && !commandsOnly && <span>{action}</span>}
          {extraAction}
          {guide?.actions?.map((command) => <HealthCommand key={command} command={command} />)}
        </Section>
      )}
      {(guide?.probe || !!evidence?.length) && (
        <Section title={t("gpuHealth.evidence")}>
          {guide?.probe && <HealthCommand command={guide.probe} />}
          <HealthEvidence fields={evidence} />
        </Section>
      )}
      {guide?.recheck && (
        <Section title={t("gpuHealth.recheck")}>
          <HealthCommand command={guide.recheck} />
        </Section>
      )}
    </div>
  );
}

/** The explanation of a finding and what it does to scheduling. */
export function GPUHealthSummary({ status, code, takesWork, runtimeRefusal, withAction = false }: { status: "OK" | "Warning" | "Error"; code?: string; takesWork?: boolean; runtimeRefusal?: ScheduleMessage; withAction?: boolean }) {
  const { t } = useTranslation("common");
  const known = !!code && knownCodes.has(code);
  const impact = takesWork === false || status === "Error" ? "stopped" : status === "Warning" ? "degraded" : "ok";
  const action = known ? findingText(t, code, "action") : "";
  const refusal = runtimeRefusal ? gpuRuntimeRefusalText(t, runtimeRefusal) : "";
  // A card's own fault explains its level; a runtime refusal is about the
  // host's admission contract. When both are present, keep the fault as the
  // summary and state the refusal as a supplementary fact, as gpuStateReason
  // already prioritizes health over runtime refusal.
  const summary = status === "OK" && refusal && !known
    ? refusal
    : known ? findingText(t, code, "summary") : t("gpuHealth.unknownSummary");
  const supplement = refusal && summary !== refusal ? refusal : "";
  return (
    <>
      <span>
        <span>{summary}</span>
        {supplement && (
          <>
            <br />
            <span>{supplement}</span>
          </>
        )}
      </span>
      <Section title={t("gpuHealth.impact")}>
        <span>{t(`gpuHealth.schedulable.${impact}`)}</span>
      </Section>
      {withAction && action && (
        <Section title={t("gpuHealth.action")}>
          <span>{action}</span>
        </Section>
      )}
    </>
  );
}

const SHORT_BADGE = "max-w-32 [&>[data-slot=badge-label]]:min-w-0 [&>[data-slot=badge-label]]:truncate";

/** A long label (English especially) stops at the badge's maximum width; its colour carries the level. */
function LevelBadge({ status, label }: { status: ComponentProps<typeof Badge>["status"]; label: string }) {
  return <Badge status={status} title={label} className={SHORT_BADGE}>{label}</Badge>;
}

/** GPUHealthTag is the health column of a GPU table: the level, and an info icon with the explanation when there is a finding. */
export default function GPUHealthTag({ gpu }: { gpu: GPUHealthFacts }) {
  const { t } = useTranslation("common");
  const InfoIcon = useIcon("info");
  // A card this node does not own has no health to show. The column asks
  // "can this card be used", and for such a card the answer is whose it is
  // instead — reading it as a fault would be wrong and alarming.
  if (!gpuOwned(gpu)) {
    return (
      <LevelBadge status="neutral" label={t(`gpuHealth.ownership.${gpu.ownership}`)} />
    );
  }
  // Somebody outside the platform is using the card. It is not faulty and
  // its health is whatever it was; what an operator needs to know is that
  // the platform is keeping off it, and who is on it.
  if (gpu.foreign_processes?.length) {
    const who = gpu.foreign_processes
      .map((p) => `${p.name} (pid ${p.pid}${p.memory_bytes ? `, ${Math.round(p.memory_bytes / 2 ** 30)} GiB` : ""})`)
      .join("\n");
    const detail = t("gpuHealth.foreignUse.detail", { processes: who });
    return (
      <Tooltip content={<span className="whitespace-pre-line">{detail}</span>}>
        <Badge status="warning" tabIndex={0} aria-label={detail} className={`${SHORT_BADGE} cursor-help`}>
          {t("gpuHealth.foreignUse.label", { count: gpu.foreign_processes.length })}
        </Badge>
      </Tooltip>
    );
  }
  const status = gpuHealthStatus(gpu);
  const label = gpuHealthLabel(t, status, gpu.health_code);
  const evidence = gpu.health_evidence ?? (gpu.health_message ? [{ name: "", value: gpu.health_message }] : undefined);
  const hasDetail = status !== "OK" || !!gpu.health_code || !!gpu.runtime_refusal;
  return (
    <span className="inline-flex items-center gap-1">
      <LevelBadge status={levelStatus[status]} label={label} />
      {hasDetail && (
        <Popover trigger="hover">
          <PopoverTrigger render={<Button variant="ghost" size="xs" iconOnly aria-label={t("gpuHealth.detailsLabel")}><InfoIcon aria-hidden="true" /></Button>} />
          <PopoverContent className="max-w-[min(92vw,560px)]">
            {/* The panel draws its own background, so what scrolls is inside it. */}
            <div className="max-h-[calc(min(70vh,var(--available-height))-2rem)] overflow-y-auto">
            <PopoverTitle>{gpuStateReason(t, gpu) || label}</PopoverTitle>
            <GPUHealthDetail status={status} code={gpu.health_code} takesWork={gpu.schedulable} runtimeRefusal={gpu.runtime_refusal} evidence={evidence} guide={gpu.health_guide} />
            </div>
          </PopoverContent>
        </Popover>
      )}
    </span>
  );
}
