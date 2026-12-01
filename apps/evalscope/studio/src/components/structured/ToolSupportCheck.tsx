import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import { useCatalogBenchmarks, useEndpoints } from "../../api/hooks/queries";
import { isToolBenchmark, probeModel, type ProbeResult, type ToolMatchOptions } from "../../api/structured";
import type { StudioTaskSpec } from "../../api/types";
import { errorText } from "../ErrorAlert";

type Checks = ("json_schema" | "tools")[];

/** What a spec needs from the engine: tool calls and/or constrained JSON (api.md §13). */
export function engineNeeds(
  spec: StudioTaskSpec,
  tagsOf: (ref: string) => string[] | undefined,
): { checks: Checks; toolChoice: ToolMatchOptions["tool_choice"]; toolRefs: string[] } {
  const per = spec.scoring.per_benchmark as Record<string, { structured?: unknown; tool_call?: unknown } | undefined>;
  const toolRefs = spec.benchmarks.map((b) => b.ref).filter((r) => isToolBenchmark(r, tagsOf(r)));
  const choices = toolRefs.map((r) => (per[r]?.tool_call as ToolMatchOptions | undefined)?.tool_choice ?? "auto");
  const toolChoice = choices.includes("auto") ? "auto" : (choices.find((c) => c !== "none") ?? "none");
  const json = spec.benchmarks.some((b) => {
    const s = per[b.ref]?.structured as { enabled?: boolean; mode?: string } | undefined;
    if (s) return s.enabled !== false && s.mode !== "json_prompt";
    return (tagsOf(b.ref) ?? []).includes("Structured");
  });
  const checks: Checks = [];
  if (json) checks.push("json_schema");
  if (toolRefs.length && toolChoice !== "none") checks.push("tools");
  return { checks, toolChoice, toolRefs };
}

function ToolResult({ r, onRetry }: { r: ProbeResult; onRetry: () => void }) {
  const { t } = useTranslation();
  if (r.supported) return <Alert type="success" showIcon message={t("structured:probe.toolsOk")} />;
  if (r.supported === false)
    return (
      <Alert
        type="error"
        showIcon
        role="alert"
        message={t(`structured:probe.tools.${r.reason === "parser_missing" ? "parser_missing" : "not_enabled"}`)}
        description={
          <Space direction="vertical" size={4}>
            <span>{t("structured:probe.toolsHint")}</span>
            {r.message ? <Typography.Text type="secondary">{r.message}</Typography.Text> : null}
            <Button size="small" onClick={onRetry}>
              {t("structured:probe.retry")}
            </Button>
          </Space>
        }
      />
    );
  return (
    <Alert
      type="warning"
      showIcon
      message={t(r.reason === "no_call" ? "structured:probe.tools.no_call" : "structured:probe.unknown")}
      description={r.message ?? undefined}
    />
  );
}

function JsonResult({ r }: { r: ProbeResult }) {
  const { t } = useTranslation();
  if (r.supported) return <Alert type="success" showIcon message={t("structured:probe.jsonOk")} />;
  if (r.supported === false)
    return (
      <Alert
        type="warning"
        showIcon
        message={t(`structured:probe.json.${r.reason === "not_json" ? "not_json" : "rejected"}`)}
        description={r.message ?? undefined}
      />
    );
  return <Alert type="warning" showIcon message={t("structured:probe.unknown")} description={r.message ?? undefined} />;
}

/**
 * Probes the chosen model before a run when the spec has tool-call benchmarks (an engine without tool
 * calling would make every row fail; creating the task is refused too) or constrained JSON output.
 */
export function ToolSupportCheck({ spec }: { spec: StudioTaskSpec }) {
  const { t } = useTranslation();
  const catalog = useCatalogBenchmarks({ include_all: true });
  const endpoints = useEndpoints();
  const tagsOf = (ref: string) => catalog.data?.items.find((b) => b.ref === ref)?.tags;
  const needs = engineNeeds(spec, tagsOf);
  const model = spec.model;
  const endpoint =
    model?.source === "endpoint" ? endpoints.data?.items.find((e) => e.id === model.endpoint_id) : undefined;
  const perRun = endpoint?.key_mode === "per_run";
  const disable = spec.params.disable_thinking ?? true;
  const probe = useQuery({
    queryKey: ["structured-probe", model, needs.checks, needs.toolChoice, disable],
    queryFn: () =>
      probeModel({ model: model!, checks: needs.checks, tool_choice: needs.toolChoice, disable_thinking: disable }),
    enabled: !!model && needs.checks.length > 0 && !perRun && !catalog.isLoading,
    staleTime: 60_000,
    retry: false,
  });
  if (!model || !needs.checks.length) return null;
  if (perRun) return <Alert type="info" showIcon message={t("structured:probe.perRun")} />;
  if (probe.isLoading || catalog.isLoading)
    return <Alert type="info" showIcon message={t("structured:probe.running")} data-testid="probe-running" />;
  if (probe.isError)
    return (
      <Alert type="warning" showIcon message={t("structured:probe.unknown")} description={errorText(probe.error)} />
    );
  const data = probe.data;
  return (
    <Space direction="vertical" size={8} style={{ width: "100%" }} data-testid="engine-probe">
      {data?.tools ? <ToolResult r={data.tools} onRetry={() => void probe.refetch()} /> : null}
      {data?.json_schema ? <JsonResult r={data.json_schema} /> : null}
    </Space>
  );
}
