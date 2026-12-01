import { CheckCircleFilled } from "@ant-design/icons";
import { Alert, Card, Select, Space, Tag, Typography } from "antd";
import type { KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { useBenchmarks, useInfo, useSuites } from "../../api/hooks/queries";
import type { ModelRef, Suite } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageSkeleton } from "../../components/misc";
import { OfflinePrepare, useUncachedSuiteBenchmarks } from "../../components/OfflinePrepare";
import { PreviewButton } from "../../components/preview/QuestionPreviewDrawer";
import { pickLocale } from "../../utils/locale";
import { applySuite, emptySpec } from "../../utils/spec";

export const MY_DATASETS = "builtin:my-datasets";

/** Suites disabled because their datasets are not cached and the hub is unreachable: how to fix that. */
function OfflineSuites({ suites }: { suites: Suite[] }) {
  const { t } = useTranslation();
  const missing = useUncachedSuiteBenchmarks(suites.map((s) => s.id));
  return (
    <Alert
      type="warning"
      showIcon
      message={t("wizard:suite.offlineTitle", { suites: suites.map((s) => pickLocale(s.name)).join(", ") })}
      description={<OfflinePrepare benchmarks={missing} />}
    />
  );
}

export function SuiteStep({
  suiteId,
  customRefs,
  onSelect,
  onCustomRefs,
  model = null,
}: {
  suiteId: string | null;
  customRefs: string[];
  onSelect: (s: Suite) => void;
  onCustomRefs: (refs: string[]) => void;
  /** the wizard's model: the preview counts lengths with its tokenizer */
  model?: ModelRef | null;
}) {
  const { t } = useTranslation();
  const suites = useSuites();
  const info = useInfo();
  const benchmarks = useBenchmarks();
  if (suites.isLoading) return <PageSkeleton rows={4} />;
  if (suites.isError) return <ErrorAlert error={suites.error} onRetry={() => void suites.refetch()} />;
  const items = suites.data?.items ?? [];

  const reason = (s: Suite) => {
    if (s.unavailable_reason === "sandbox_unavailable") {
      const why = info.data?.features.sandbox_reason;
      return t("wizard:suite.unavailable.sandbox", {
        reason: why ? t(`wizard:suite.sandboxReason.${why}`) : t("wizard:suite.sandboxReason.unknown"),
      });
    }
    if (s.unavailable_reason) return t(`wizard:suite.unavailable.${s.unavailable_reason}`);
    return null;
  };

  const pick = (s: Suite) => {
    if (s.available || s.id === MY_DATASETS) onSelect(s);
  };
  const onKey = (e: KeyboardEvent, s: Suite) => {
    // Space selects; Enter selects an unselected card, and on the selected
    // card bubbles up to the wizard, which advances to the next step.
    if (e.key === " ") {
      e.preventDefault();
      pick(s);
    } else if (e.key === "Enter" && suiteId !== s.id) {
      e.preventDefault();
      e.stopPropagation();
      pick(s);
    }
  };

  const usable = (benchmarks.data?.items ?? []).filter((b) => b.materialized.ok);
  const rowsOf = (b: (typeof usable)[number]) => Object.values(b.materialized.subsets).reduce((x, y) => x + y, 0);
  // "My datasets" has no fixed size: it is the sum of the custom benchmarks picked below.
  const customSamples = usable
    .filter((b) => customRefs.includes(`custom:${b.name}`))
    .reduce((n, b) => n + rowsOf(b), 0);
  const estimateOf = (s: Suite) => (s.id === MY_DATASETS ? customSamples : s.estimate.samples);
  const offlineSuites = items.filter((s) => s.unavailable_reason === "dataset_offline");
  const previewSpec = (suite: Suite, refs?: string[]) => {
    const spec = { ...applySuite(emptySpec(info.data), suite, info.data), model };
    return refs ? { ...spec, benchmarks: refs.map((ref) => ({ ref, args: {} })) } : spec;
  };

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {offlineSuites.length ? <OfflineSuites suites={offlineSuites} /> : null}
      <div className="studio-grid" role="radiogroup" aria-label={t("wizard:suite.title")}>
        {items.map((s) => {
          const selected = s.id === suiteId;
          const disabled = !s.available && s.id !== MY_DATASETS;
          const why = disabled ? reason(s) : null;
          return (
            <Card
              key={s.id}
              size="small"
              role="radio"
              aria-checked={selected}
              aria-disabled={disabled}
              tabIndex={disabled ? -1 : 0}
              className={`studio-suite-card${selected ? " selected" : ""}${disabled ? " disabled" : ""}`}
              onClick={() => pick(s)}
              onKeyDown={(e) => onKey(e, s)}
              title={
                <Space size={6}>
                  {selected ? <CheckCircleFilled style={{ color: "var(--ant-color-primary)" }} /> : null}
                  <span>{pickLocale(s.name)}</span>
                </Space>
              }
              extra={
                estimateOf(s) != null ? (
                  <Typography.Text type="secondary">
                    {t("wizard:suite.items", { count: estimateOf(s) ?? 0 })}
                  </Typography.Text>
                ) : null
              }
            >
              <Typography.Paragraph style={{ marginBottom: 6 }}>{pickLocale(s.description)}</Typography.Paragraph>
              <Space size={4} wrap>
                {s.requires.includes("sandbox") ? <Tag color="blue">{t("common:benchmark.needsSandbox")}</Tag> : null}
                {s.requires.includes("judge") ? <Tag color="blue">{t("common:benchmark.needsJudge")}</Tag> : null}
                {!s.builtin ? <Tag>{t("wizard:suite.userSuite")}</Tag> : null}
                {s.id !== MY_DATASETS && s.benchmarks.length ? (
                  <PreviewButton
                    size="small"
                    type="link"
                    spec={() => previewSpec(s)}
                    title={t("preview:drawerTitle", { name: pickLocale(s.name) })}
                    aria-label={t("preview:buttonAria", { name: pickLocale(s.name) })}
                  />
                ) : null}
              </Space>
              {why ? (
                <Typography.Paragraph type="warning" style={{ margin: "6px 0 0", fontSize: 12 }}>
                  {why}
                </Typography.Paragraph>
              ) : null}
            </Card>
          );
        })}
      </div>
      {suiteId === MY_DATASETS ? (
        <Card
          size="small"
          title={t("wizard:suite.myDatasets")}
          extra={
            customRefs.length ? (
              <PreviewButton
                size="small"
                spec={() =>
                  previewSpec(
                    items.find((x) => x.id === MY_DATASETS)!,
                    customRefs,
                  )
                }
                title={t("preview:drawerTitle", { name: t("wizard:suite.myDatasets") })}
              />
            ) : null
          }
        >
          {usable.length === 0 && !benchmarks.isLoading ? (
            <Alert
              type="info"
              showIcon
              message={t("wizard:suite.noCustom")}
              action={<Link to="/datasets/benchmarks/new">{t("wizard:suite.createCustom")}</Link>}
            />
          ) : (
            <Select
              mode="multiple"
              aria-label={t("wizard:suite.myDatasets")}
              style={{ width: "100%" }}
              loading={benchmarks.isLoading}
              value={customRefs}
              onChange={onCustomRefs}
              placeholder={t("wizard:suite.pickCustom")}
              options={usable.map((b) => ({
                value: `custom:${b.name}`,
                label: `${b.display_name || b.name} (${rowsOf(b)})`,
              }))}
            />
          )}
        </Card>
      ) : null}
    </Space>
  );
}
