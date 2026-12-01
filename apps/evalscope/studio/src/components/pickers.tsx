import { Select, Space, Tag, Typography } from "antd";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useCatalogBenchmarks, useEndpoints, useModels } from "../api/hooks/queries";
import type { CatalogBenchmark, ModelGroup, ModelRef } from "../api/types";
import { pickLocale } from "../utils/locale";
import { modelRefKey, modelRefLabel, parseModelRefKey } from "../utils/spec";

type Opt = { value: string; label: string };

function useModelOptions(search: string, extraRefs: (ModelRef | null | undefined)[]) {
  const { t } = useTranslation();
  const models = useModels();
  const endpoints = useEndpoints();
  const groups: ModelGroup[] = useMemo(() => models.data?.groups ?? [], [models.data]);
  const options = useMemo(() => {
    const out: { label: string; title: string; options: Opt[] }[] = groups.map((g) => ({
      label:
        g.source === "platform"
          ? t("common:model.platformGroup")
          : g.ok
            ? g.name
            : `${g.name} (${t("common:model.typeName")})`,
      title: g.name,
      options: g.models.map((m) => ({ value: modelRefKey(m.ref), label: m.model })),
    }));
    // Keep the current value visible even when the model list no longer has it.
    const known = new Set(out.flatMap((g) => g.options.map((o) => o.value)));
    const extra = extraRefs.filter((r): r is ModelRef => !!r && !known.has(modelRefKey(r)));
    if (extra.length)
      out.unshift({
        label: t("common:model.current"),
        title: "current",
        options: extra.map((r) => ({ value: modelRefKey(r), label: modelRefLabel(r, endpoints.data?.items) })),
      });
    const s = search.trim();
    if (s) {
      const manual: Opt[] = [];
      if (!groups.length || groups.some((g) => g.source === "platform") || !models.data)
        manual.push({
          value: modelRefKey({ source: "platform", model: s }),
          label: t("common:model.manualPlatform", { name: s }),
        });
      for (const ep of endpoints.data?.items ?? [])
        manual.push({
          value: modelRefKey({ source: "endpoint", endpoint_id: ep.id, model: s }),
          label: t("common:model.manualEndpoint", { name: s, endpoint: ep.name }),
        });
      out.push({ label: t("common:model.manualGroup"), title: "manual", options: manual });
    }
    return out;
  }, [groups, search, extraRefs, endpoints.data, models.data, t]);
  return { options, models, endpoints };
}

export function ModelPicker({
  value,
  onChange,
  id,
  placeholder,
  allowClear,
  ariaLabel,
}: {
  value: ModelRef | null | undefined;
  onChange: (v: ModelRef | null) => void;
  id?: string;
  placeholder?: string;
  allowClear?: boolean;
  ariaLabel?: string;
}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const extra = useMemo(() => [value], [value]);
  const { options, models } = useModelOptions(search, extra);
  return (
    <Select
      id={id}
      aria-label={ariaLabel ?? t("common:model.label")}
      showSearch
      allowClear={allowClear}
      loading={models.isLoading}
      value={value ? modelRefKey(value) : undefined}
      placeholder={placeholder ?? t("common:model.placeholder")}
      onSearch={setSearch}
      onChange={(v?: string) => {
        setSearch("");
        onChange(v ? parseModelRefKey(v) : null);
      }}
      options={options}
      optionFilterProp="label"
      notFoundContent={models.isError ? t("common:model.loadFailed") : t("common:model.none")}
      style={{ width: "100%" }}
    />
  );
}

export function ModelMultiPicker({
  value,
  onChange,
  id,
  ariaLabel,
}: {
  value: ModelRef[];
  onChange: (v: ModelRef[]) => void;
  id?: string;
  ariaLabel?: string;
}) {
  const { t } = useTranslation();
  const [search, setSearch] = useState("");
  const { options, models } = useModelOptions(search, value);
  return (
    <Select
      id={id}
      mode="multiple"
      aria-label={ariaLabel ?? t("common:model.label")}
      showSearch
      loading={models.isLoading}
      value={value.map(modelRefKey)}
      placeholder={t("common:model.placeholderMany")}
      onSearch={setSearch}
      onChange={(vs: string[]) => {
        setSearch("");
        onChange(vs.map(parseModelRefKey).filter((r): r is ModelRef => !!r));
      }}
      options={options}
      optionFilterProp="label"
      style={{ width: "100%" }}
    />
  );
}

export function BenchmarkTags({ b }: { b: CatalogBenchmark }) {
  const { t } = useTranslation();
  return (
    <>
      {b.kind === "custom" ? <Tag color="purple">{t("common:benchmark.custom")}</Tag> : null}
      {b.kind === "builtin" ? (
        b.cached ? (
          <Tag color="green">{t("common:benchmark.cached")}</Tag>
        ) : (
          <Tag color="orange">{t("common:benchmark.needsDownload")}</Tag>
        )
      ) : null}
      {b.requires.includes("sandbox") ? <Tag color="blue">{t("common:benchmark.needsSandbox")}</Tag> : null}
      {b.requires.includes("judge") ? <Tag color="blue">{t("common:benchmark.needsJudge")}</Tag> : null}
    </>
  );
}

export function BenchmarkPicker({
  value,
  onChange,
  id,
  ariaLabel,
  includeAll,
}: {
  value: string[];
  onChange: (refs: string[]) => void;
  id?: string;
  ariaLabel?: string;
  includeAll?: boolean;
}) {
  const { t } = useTranslation();
  const cat = useCatalogBenchmarks(includeAll ? { include_all: true } : {});
  const items = cat.data?.items ?? [];
  const known = new Set(items.map((b) => b.ref));
  const groups = [
    { label: t("common:benchmark.groupCustom"), options: items.filter((b) => b.kind === "custom") },
    { label: t("common:benchmark.groupBuiltin"), options: items.filter((b) => b.kind === "builtin") },
  ]
    .filter((g) => g.options.length)
    .map((g) => ({
      label: g.label,
      title: g.label,
      options: g.options.map((b) => ({
        value: b.ref,
        label: b.pretty_name || b.name,
        search: `${b.ref} ${b.pretty_name} ${pickLocale(b.description)}`,
        b,
      })),
    }));
  const unknown = value.filter((r) => !known.has(r));
  if (unknown.length && cat.data)
    groups.unshift({
      label: t("common:benchmark.groupOther"),
      title: "other",
      options: unknown.map((r) => ({ value: r, label: r, search: r, b: undefined as unknown as CatalogBenchmark })),
    });
  return (
    <Select
      id={id}
      mode="multiple"
      aria-label={ariaLabel ?? t("common:benchmark.label")}
      loading={cat.isLoading}
      value={value}
      onChange={onChange}
      options={groups}
      optionFilterProp="search"
      placeholder={t("common:benchmark.placeholder")}
      style={{ width: "100%" }}
      optionRender={(o) => {
        const b = (o.data as { b?: CatalogBenchmark }).b;
        return (
          <Space size={4} wrap>
            <span>{o.label}</span>
            {b ? (
              <>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {b.total_samples}
                </Typography.Text>
                <BenchmarkTags b={b} />
              </>
            ) : null}
          </Space>
        );
      }}
    />
  );
}
