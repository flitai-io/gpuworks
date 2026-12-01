import { ArrowLeftOutlined, QuestionCircleOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Form, Input, Select, Space } from "antd";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams } from "react-router-dom";
import { StudioApiError } from "../../api/client";
import { createScorer, updateScorer } from "../../api/endpoints/custom";
import { qk, useMetricsCatalog, useScorer } from "../../api/hooks/queries";
import type { Scorer, ScorerTestResponse } from "../../api/types";
import { CodeEditor, type EditorMarker } from "../../components/CodeEditor";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageHeader, PageSkeleton } from "../../components/misc";
import { useSaveWithConflict } from "../../components/revision";
import { currentLocale } from "../../utils/locale";
import { ScorerHelpDrawer } from "./ScorerHelpDrawer";
import { ScorerTryout } from "./ScorerTryout";
import { emptyRow, parseRow, rowFromExample, formatScorerError, type TestRow } from "./scorerRows";
import { defaultScorerCode, defaultScorerExample } from "./scorerTemplates";
import { enc } from "./shared";

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;

export default function ScorerEditor() {
  const { t } = useTranslation();
  const { name = "new" } = useParams();
  const isNew = name === "new";
  const q = useScorer(isNew ? undefined : name);

  if (isNew) return <ScorerForm key="new" obj={null} />;
  if (q.isLoading) return <PageSkeleton />;
  if (q.isError || !q.data)
    return (
      <>
        <PageHeader title={t("scoring:scorer.title.edit")} />
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />
        <Link to="/scoring?tab=scorers">{t("scoring:common.backToList")}</Link>
      </>
    );
  return <ScorerForm key={q.data.name} obj={q.data} />;
}

function rowsOf(obj: Scorer | null): TestRow[] {
  if (!obj) return [rowFromExample(defaultScorerExample)];
  return obj.examples.length ? obj.examples.map(rowFromExample) : [emptyRow()];
}

function ScorerForm({ obj }: { obj: Scorer | null }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const save = useSaveWithConflict();
  const metrics = useMetricsCatalog();

  const editing = !!obj;
  const [name, setName] = useState(obj?.name ?? "");
  const [description, setDescription] = useState(obj?.description ?? "");
  const [reportMetric, setReportMetric] = useState(obj?.report_metric ?? "accuracy");
  const [code, setCode] = useState(() => obj?.code ?? defaultScorerCode(currentLocale()));
  const [rows, setRows] = useState<TestRow[]>(() => rowsOf(obj));
  const [revision, setRevision] = useState<number | undefined>(obj?.revision);
  const [showErrors, setShowErrors] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  const [saveMarkers, setSaveMarkers] = useState<{ code: string; items: EditorMarker[] } | null>(null);
  const [lastRun, setLastRun] = useState<{ res: ScorerTestResponse; code: string } | null>(null);
  const [helpOpen, setHelpOpen] = useState(false);

  const nameBad = !editing && name !== "" && !NAME_RE.test(name);
  const nameMissing = !editing && showErrors && name === "";
  const rowsBad = rows.some((r) => !parseRow(r).ok);

  // Markers belong to the code they were produced for; any edit clears them.
  const activeRun = lastRun && lastRun.code === code ? lastRun : null;
  const activeSave = saveMarkers && saveMarkers.code === code ? saveMarkers : null;
  const markers = useMemo<EditorMarker[]>(() => {
    const out: EditorMarker[] = [];
    const tr = t as unknown as (key: string, opts?: Record<string, unknown>) => string;
    if (activeRun) {
      const le = activeRun.res.load_error;
      if (le?.line != null) out.push({ line: le.line, message: formatScorerError(tr, le) });
      for (const r of activeRun.res.results)
        if (r.error?.line != null) out.push({ line: r.error.line, message: formatScorerError(tr, r.error) });
    }
    if (activeSave) out.push(...activeSave.items);
    const seen = new Set<string>();
    return out.filter((m) => {
      const k = `${m.line}:${m.message}`;
      if (seen.has(k)) return false;
      seen.add(k);
      return true;
    });
  }, [activeRun, activeSave, t]);

  const metricOptions = useMemo(() => {
    const names = metrics.data?.report_names ?? [];
    return (names.includes(reportMetric) ? names : [reportMetric, ...names]).map((n) => ({ value: n, label: n }));
  }, [metrics.data, reportMetric]);

  const applyServer = (cur: Scorer) => {
    setDescription(cur.description);
    setReportMetric(cur.report_metric);
    setCode(cur.code);
    setRows(rowsOf(cur));
    setRevision(cur.revision);
    setSaveError(null);
    setSaveMarkers(null);
  };

  const onFinish = async () => {
    setShowErrors(true);
    if ((!editing && !NAME_RE.test(name)) || rowsBad) return;
    const examples = rows.flatMap((r) => {
      const p = parseRow(r);
      return p.ok ? [p.value] : [];
    });
    const body = { name, description, report_metric: reportMetric, code, examples };
    setSaving(true);
    setSaveError(null);
    setSaveMarkers(null);
    try {
      if (!editing) {
        const created = await createScorer(body);
        qc.setQueryData(qk.scorer(created.name), created);
        void qc.invalidateQueries({ queryKey: qk.scorers });
        message.success(t("common:save.saved"));
        navigate(`/scoring/scorers/${enc(created.name)}`, { replace: true });
      } else {
        await save<Scorer, Scorer>((rev) => updateScorer(obj.name, { ...body, revision: rev }), revision, {
          onReload: (cur) => {
            qc.setQueryData(qk.scorer(obj.name), cur);
            applyServer(cur);
          },
          onSaved: (v) => {
            qc.setQueryData(qk.scorer(obj.name), v);
            void qc.invalidateQueries({ queryKey: qk.scorers });
            setRevision(v.revision);
          },
        });
      }
    } catch (e) {
      setSaveError(e);
      if (e instanceof StudioApiError && e.code === "scorer.invalid_code") {
        const items = e.details
          .filter((d) => d.line != null)
          .map((d) => ({ line: d.line as number, message: d.message }));
        setSaveMarkers({ code, items });
      }
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHeader
        title={
          <Space>
            <Button
              type="text"
              icon={<ArrowLeftOutlined aria-hidden />}
              aria-label={t("common:action.back")}
              onClick={() => navigate("/scoring?tab=scorers")}
            />
            <span>{editing ? t("scoring:scorer.title.edit") : t("scoring:scorer.title.new")}</span>
          </Space>
        }
        extra={
          <Button icon={<QuestionCircleOutlined aria-hidden />} onClick={() => setHelpOpen(true)}>
            {t("scoring:scorer.help.button")}
          </Button>
        }
      />
      <ScorerHelpDrawer
        open={helpOpen}
        onClose={() => setHelpOpen(false)}
        onUseExample={(c) => {
          setCode(c);
          setHelpOpen(false);
          message.success(t("scoring:scorer.help.applied"));
        }}
      />
      <div className="studio-split">
        <Card>
          <Form layout="vertical" onFinish={() => void onFinish()}>
            {saveError ? <ErrorAlert error={saveError} /> : null}
            <Form.Item
              label={t("scoring:common.field.name")}
              htmlFor="scorer-name"
              required
              extra={editing ? t("scoring:scorer.nameLocked") : t("scoring:scorer.nameHelp")}
              validateStatus={nameBad || nameMissing ? "error" : undefined}
              help={
                nameBad ? t("scoring:scorer.nameInvalid") : nameMissing ? t("scoring:common.nameRequired") : undefined
              }
            >
              <Input
                id="scorer-name"
                value={name}
                disabled={editing}
                maxLength={64}
                onChange={(e) => setName(e.target.value)}
              />
            </Form.Item>
            <Form.Item label={t("scoring:common.field.description")} htmlFor="scorer-description">
              <Input.TextArea
                id="scorer-description"
                value={description}
                autoSize={{ minRows: 2, maxRows: 5 }}
                onChange={(e) => setDescription(e.target.value)}
              />
            </Form.Item>
            <Form.Item
              label={t("scoring:scorer.reportMetric")}
              htmlFor="scorer-metric"
              extra={t("scoring:scorer.reportMetricHelp")}
            >
              <Select
                id="scorer-metric"
                value={reportMetric}
                loading={metrics.isLoading}
                options={metricOptions}
                onChange={setReportMetric}
                style={{ maxWidth: 320 }}
              />
            </Form.Item>
            <Form.Item label={t("scoring:scorer.code")} extra={t("scoring:scorer.codeHelp")}>
              <CodeEditor
                language="python"
                ariaLabel="scorer.py"
                value={code}
                minHeight="360px"
                markers={markers}
                onChange={setCode}
              />
            </Form.Item>
            <Button type="primary" htmlType="submit" loading={saving}>
              {t("common:action.save")}
            </Button>
          </Form>
        </Card>
        <ScorerTryout
          code={code}
          rows={rows}
          onRowsChange={setRows}
          onResult={(res, c) => setLastRun(res ? { res, code: c } : null)}
        />
      </div>
    </>
  );
}
