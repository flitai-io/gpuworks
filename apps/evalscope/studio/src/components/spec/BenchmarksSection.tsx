import { DeleteOutlined } from "@ant-design/icons";
import { Button, Card, Col, Form, InputNumber, Row, Select, Space, Typography } from "antd";
import { useTranslation } from "react-i18next";
import {
  useCatalogBenchmarks,
  useExtractors,
  useMetricsCatalog,
  useScorers,
  useSuites,
  useInfo,
} from "../../api/hooks/queries";
import type { PerBenchmarkScoring, SpecBenchmark, StudioTaskSpec } from "../../api/types";
import { pickLocale } from "../../utils/locale";
import { applySuite, benchmarkLabel } from "../../utils/spec";
import { BenchmarkPicker, BenchmarkTags } from "../pickers";
import { BenchmarkStructuredRow } from "../structured/BenchmarkStructuredRow";

const EMPTY_SCORING: PerBenchmarkScoring = { extractor_id: null, metrics: null, scorer: null };

export function BenchmarksSection({
  spec,
  onChange,
  idPrefix,
}: {
  spec: StudioTaskSpec;
  onChange: (s: StudioTaskSpec) => void;
  idPrefix: string;
}) {
  const { t } = useTranslation();
  const info = useInfo();
  const suites = useSuites();
  const catalog = useCatalogBenchmarks({ include_all: true });
  const extractors = useExtractors();
  const metrics = useMetricsCatalog();
  const scorers = useScorers();
  const cat = catalog.data?.items ?? [];

  const setBenchmarks = (refs: string[]) => {
    const keep = new Map(spec.benchmarks.map((b) => [b.ref, b]));
    const benchmarks: SpecBenchmark[] = refs.map((r) => keep.get(r) ?? { ref: r, args: {} });
    const per_benchmark = Object.fromEntries(
      Object.entries(spec.scoring.per_benchmark).filter(([r]) => refs.includes(r)),
    );
    onChange({ ...spec, benchmarks, scoring: { ...spec.scoring, per_benchmark } });
  };
  const setArgs = (i: number, args: SpecBenchmark["args"]) => {
    const benchmarks = spec.benchmarks.map((b, j) => (j === i ? { ...b, args } : b));
    onChange({ ...spec, benchmarks });
  };
  const setScoring = (ref: string, patch: Partial<PerBenchmarkScoring>) => {
    const cur = spec.scoring.per_benchmark[ref] ?? EMPTY_SCORING;
    const next = { ...cur, ...patch };
    const per_benchmark = { ...spec.scoring.per_benchmark };
    if (!next.extractor_id && !next.metrics?.length && !next.scorer && !next.structured && !next.tool_call)
      delete per_benchmark[ref];
    else per_benchmark[ref] = next;
    onChange({ ...spec, scoring: { ...spec.scoring, per_benchmark } });
  };

  const extractorOptions = (extractors.data?.items ?? []).map((e) => ({ value: e.id, label: pickLocale(e.name) }));
  const scorerOptions = (scorers.data?.items ?? []).map((s) => ({ value: s.name, label: s.name }));

  return (
    <>
      <Row gutter={16}>
        <Col xs={24} md={10}>
          <Form.Item
            label={t("templates:form.suite")}
            htmlFor={`${idPrefix}-suite`}
            help={t("templates:form.suiteHelp")}
          >
            <Select
              id={`${idPrefix}-suite`}
              allowClear
              value={spec.suite_id ?? undefined}
              placeholder={t("templates:form.suitePlaceholder")}
              loading={suites.isLoading}
              options={(suites.data?.items ?? []).map((s) => ({
                value: s.id,
                label: pickLocale(s.name),
                disabled: !s.available,
              }))}
              onChange={(id?: string) => {
                const s = suites.data?.items.find((x) => x.id === id);
                if (!s) return onChange({ ...spec, suite_id: null });
                onChange(applySuite(spec, s, info.data));
              }}
            />
          </Form.Item>
        </Col>
        <Col xs={24} md={14}>
          <Form.Item label={t("templates:form.benchmarks")} htmlFor={`${idPrefix}-benchmarks`} required>
            <BenchmarkPicker
              id={`${idPrefix}-benchmarks`}
              includeAll
              value={spec.benchmarks.map((b) => b.ref)}
              onChange={setBenchmarks}
              ariaLabel={t("templates:form.benchmarks")}
            />
          </Form.Item>
        </Col>
      </Row>
      <Space direction="vertical" style={{ width: "100%" }} size={8}>
        {spec.benchmarks.map((b, i) => {
          const c = cat.find((x) => x.ref === b.ref);
          const sc = spec.scoring.per_benchmark[b.ref] ?? EMPTY_SCORING;
          const name = benchmarkLabel(b.ref, cat);
          const kind = b.ref.startsWith("custom:") ? "custom" : "builtin";
          return (
            <Card
              key={b.ref}
              size="small"
              title={
                <Space size={6} wrap>
                  <span>{name}</span>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {b.ref}
                  </Typography.Text>
                  {c ? <BenchmarkTags b={c} /> : null}
                </Space>
              }
              extra={
                <Button
                  size="small"
                  type="text"
                  icon={<DeleteOutlined aria-hidden />}
                  aria-label={t("templates:form.removeBenchmark", { name })}
                  onClick={() => setBenchmarks(spec.benchmarks.filter((x) => x.ref !== b.ref).map((x) => x.ref))}
                />
              }
            >
              <Row gutter={12}>
                <Col xs={24} md={12}>
                  <Form.Item
                    label={t("templates:form.subsets")}
                    htmlFor={`${idPrefix}-${i}-subsets`}
                    style={{ marginBottom: 8 }}
                  >
                    <Select
                      id={`${idPrefix}-${i}-subsets`}
                      mode="tags"
                      allowClear
                      placeholder={t("templates:form.allSubsets")}
                      value={b.args.subset_list ?? []}
                      options={(c?.subsets ?? []).map((s) => ({ value: s, label: s }))}
                      onChange={(v: string[]) => setArgs(i, { ...b.args, subset_list: v.length ? v : undefined })}
                    />
                  </Form.Item>
                </Col>
                {kind === "builtin" ? (
                  <Col xs={12} md={6}>
                    <Form.Item
                      label={t("templates:form.fewShot")}
                      htmlFor={`${idPrefix}-${i}-fewshot`}
                      style={{ marginBottom: 8 }}
                    >
                      <InputNumber
                        id={`${idPrefix}-${i}-fewshot`}
                        min={0}
                        max={32}
                        style={{ width: "100%" }}
                        placeholder={c ? String(c.few_shot_num) : undefined}
                        value={b.args.few_shot_num ?? null}
                        onChange={(v) => setArgs(i, { ...b.args, few_shot_num: v ?? undefined })}
                      />
                    </Form.Item>
                  </Col>
                ) : null}
              </Row>
              <Row gutter={12}>
                <Col xs={24} md={8}>
                  <Form.Item
                    label={t("templates:form.extractor")}
                    htmlFor={`${idPrefix}-${i}-extractor`}
                    style={{ marginBottom: 0 }}
                  >
                    <Select
                      id={`${idPrefix}-${i}-extractor`}
                      allowClear
                      placeholder={t("templates:form.benchmarkDefault")}
                      value={sc.extractor_id ?? undefined}
                      options={extractorOptions}
                      onChange={(v?: string) => setScoring(b.ref, { extractor_id: v ?? null })}
                    />
                  </Form.Item>
                </Col>
                <Col xs={24} md={8}>
                  <Form.Item
                    label={t("templates:form.metrics")}
                    htmlFor={`${idPrefix}-${i}-metrics`}
                    style={{ marginBottom: 0 }}
                  >
                    <Select
                      id={`${idPrefix}-${i}-metrics`}
                      mode="multiple"
                      allowClear
                      placeholder={t("templates:form.benchmarkDefault")}
                      value={(sc.metrics ?? []).filter((m): m is string => typeof m === "string")}
                      options={(metrics.data?.items ?? []).map((m) => ({ value: m.name, label: m.name }))}
                      onChange={(v: string[]) => setScoring(b.ref, { metrics: v.length ? v : null })}
                    />
                  </Form.Item>
                </Col>
                <Col xs={24} md={8}>
                  <Form.Item
                    label={t("templates:form.scorer")}
                    htmlFor={`${idPrefix}-${i}-scorer`}
                    style={{ marginBottom: 0 }}
                    tooltip={kind === "builtin" ? t("templates:form.scorerBuiltinNote") : undefined}
                  >
                    <Select
                      id={`${idPrefix}-${i}-scorer`}
                      allowClear
                      // Unset keeps a custom benchmark's own scorer; built-in benchmarks have none.
                      placeholder={t(kind === "builtin" ? "templates:form.none" : "templates:form.benchmarkDefault")}
                      value={sc.scorer ?? undefined}
                      options={scorerOptions}
                      onChange={(v?: string) => setScoring(b.ref, { scorer: v ?? null })}
                    />
                  </Form.Item>
                </Col>
              </Row>
              <BenchmarkStructuredRow
                refName={b.ref}
                tags={c?.tags}
                idPrefix={`${idPrefix}-${i}`}
                scoring={sc}
                onChange={(patch) => setScoring(b.ref, patch)}
              />
            </Card>
          );
        })}
      </Space>
    </>
  );
}
