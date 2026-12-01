import { ReloadOutlined } from "@ant-design/icons";
import { Alert, Button, Input, Pagination, Segmented, Select, Space, Typography } from "antd";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { PreviewSet } from "../../api/types";
import { ErrorAlert } from "../ErrorAlert";
import { EmptyState, PageSkeleton } from "../misc";
import { usePreviewSamples } from "./hooks";
import { SampleCard } from "./SampleCard";

export type Order = "index" | "random" | "longest";
const PAGE_SIZE = 10;

/** Paged browser over a rendered preview set: filter by benchmark/subset, search, shuffle, longest first. */
export function QuestionBrowser({
  set,
  lengthsKey,
  initialOrder = "index",
}: {
  set: PreviewSet;
  lengthsKey?: string;
  initialOrder?: Order;
}) {
  const { t } = useTranslation();
  const ready = useMemo(() => set.units.filter((u) => u.state === "ready"), [set.units]);
  // Preselect only a single-benchmark set: while others still render, "one ready" is not "the only one".
  const [unit, setUnit] = useState<string | undefined>(set.units.length === 1 ? set.units[0].unit : undefined);
  const [subset, setSubset] = useState<string | undefined>(undefined);
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const [order, setOrder] = useState<Order>(initialOrder);
  const [seed, setSeed] = useState(() => Math.floor(Math.random() * 1_000_000));
  const [page, setPage] = useState(1);

  useEffect(() => setOrder(initialOrder), [initialOrder]);
  useEffect(() => {
    const id = setTimeout(() => setQ(text.trim()), 300);
    return () => clearTimeout(id);
  }, [text]);
  useEffect(() => setPage(1), [unit, subset, q, order, seed]);

  const subsets = useMemo(() => {
    const units = unit ? ready.filter((u) => u.unit === unit) : ready;
    return [...new Set(units.flatMap((u) => u.subsets.map((s) => s.name)))];
  }, [ready, unit]);
  const labels = useMemo(() => Object.fromEntries(set.units.map((u) => [u.unit, u.label])), [set.units]);
  const inexact = ready.filter((u) => u.exact === false);

  const samples = usePreviewSamples(
    set.id,
    {
      unit,
      subset,
      q: q || undefined,
      order,
      seed: order === "random" ? seed : undefined,
      page,
      page_size: PAGE_SIZE,
      lengths: lengthsKey,
    },
    true,
    ready.map((u) => u.unit).join(","),
  );
  const data = samples.data;

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Space wrap>
        {ready.length > 1 ? (
          <Select
            allowClear
            aria-label={t("preview:filter.benchmark")}
            placeholder={t("preview:filter.allBenchmarks")}
            style={{ minWidth: 180 }}
            value={unit}
            onChange={(v?: string) => {
              setUnit(v);
              setSubset(undefined);
            }}
            options={ready.map((u) => ({ value: u.unit, label: `${u.label} (${u.total ?? 0})` }))}
          />
        ) : null}
        {subsets.length > 1 ? (
          <Select
            allowClear
            aria-label={t("preview:filter.subset")}
            placeholder={t("preview:filter.allSubsets")}
            style={{ minWidth: 160 }}
            value={subset}
            onChange={(v?: string) => setSubset(v)}
            options={subsets.map((s) => ({ value: s, label: s }))}
          />
        ) : null}
        <Input.Search
          allowClear
          aria-label={t("preview:filter.search")}
          placeholder={t("preview:filter.search")}
          style={{ width: 220 }}
          value={text}
          onChange={(e) => setText(e.target.value)}
          onSearch={(v) => setQ(v.trim())}
        />
        <Segmented
          aria-label={t("preview:order.label")}
          value={order}
          onChange={(v) => setOrder(v as Order)}
          options={[
            { value: "index", label: t("preview:order.index") },
            { value: "random", label: t("preview:order.random") },
            { value: "longest", label: t("preview:order.longest") },
          ]}
        />
        {order === "random" ? (
          <Button icon={<ReloadOutlined />} onClick={() => setSeed(Math.floor(Math.random() * 1_000_000))}>
            {t("preview:order.reshuffle")}
          </Button>
        ) : null}
      </Space>
      {inexact.length ? (
        <Alert
          type="info"
          showIcon
          message={t("preview:inexact", {
            names: inexact.map((u) => u.label).join(", "),
            reason: t(`preview:inexactReason.${inexact[0].inexact_reason ?? "custom_inference"}`),
          })}
        />
      ) : null}
      {samples.error ? <ErrorAlert error={samples.error} onRetry={() => void samples.refetch()} /> : null}
      {samples.isLoading ? <PageSkeleton rows={4} /> : null}
      {data && !data.items.length ? <EmptyState title={t("preview:empty")} /> : null}
      {data?.items.length ? (
        <>
          <Typography.Text type="secondary" aria-live="polite">
            {t("preview:total", { count: data.total })}
          </Typography.Text>
          {data.items.map((s) => (
            <SampleCard key={`${s.unit}-${s.subset}-${s.index}`} sample={s} label={labels[s.unit] ?? s.ref} />
          ))}
          <Pagination
            current={data.page}
            pageSize={data.page_size}
            total={data.total}
            showSizeChanger={false}
            onChange={setPage}
            size="small"
          />
        </>
      ) : null}
    </Space>
  );
}
