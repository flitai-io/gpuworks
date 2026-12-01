import { ArrowLeftOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  App,
  Button,
  Card,
  Form,
  Input,
  InputNumber,
  Segmented,
  Select,
  Space,
  Switch,
  Tabs,
  Typography,
} from "antd";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useParams, useSearchParams } from "react-router-dom";
import { createJudge, updateJudge } from "../../api/endpoints/custom";
import { qk } from "../../api/hooks/queries";
import type { InlineError, JudgeSaveResponse, JudgeTemplate } from "../../api/types";
import { CodeEditor } from "../../components/CodeEditor";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { PageHeader, PageSkeleton } from "../../components/misc";
import { ModelPicker } from "../../components/pickers";
import { useSaveWithConflict } from "../../components/revision";
import { pickLocale } from "../../utils/locale";
import { JudgePreviewPanel } from "./JudgePreviewPanel";
import { JudgeTryoutPanel } from "./JudgeTryoutPanel";
import {
  AGGREGATIONS,
  emptyValues,
  hasBlockingIssue,
  judgeIssues,
  parseGenConfig,
  PLACEHOLDERS,
  toInput,
  valuesFrom,
  type JudgeValues,
} from "./judgeModel";
import { ScaleTable } from "./ScaleTable";
import { BuiltinTags, enc, qkJudge, useJudge } from "./shared";

export default function JudgeEditor() {
  const { t } = useTranslation();
  const { id = "new" } = useParams();
  const [sp] = useSearchParams();
  const from = sp.get("from");
  const isNew = id === "new";
  const own = useJudge(isNew ? undefined : id);
  const seed = useJudge(isNew ? (from ?? undefined) : undefined);

  if (isNew && !from) return <JudgeForm key="new" obj={null} asCopy={false} />;
  const q = isNew ? seed : own;
  if (q.isLoading) return <PageSkeleton />;
  if (q.isError || !q.data)
    return (
      <>
        <PageHeader title={t("scoring:judge.title.edit")} />
        <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />
        <Link to="/scoring?tab=judges">{t("scoring:common.backToList")}</Link>
      </>
    );
  return <JudgeForm key={`${isNew ? "copy" : "edit"}:${q.data.id}`} obj={q.data} asCopy={isNew} />;
}

function JudgeForm({ obj, asCopy }: { obj: JudgeTemplate | null; asCopy: boolean }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const save = useSaveWithConflict();

  const editing = !!obj && !asCopy;
  const readOnly = editing && obj.builtin;

  const [v, setV] = useState<JudgeValues>(() =>
    obj
      ? valuesFrom(obj, asCopy ? t("scoring:common.copyName", { name: pickLocale(obj.name) }) : undefined)
      : emptyValues(t),
  );
  const [revision, setRevision] = useState<number | undefined>(editing ? obj.revision : undefined);
  const [showErrors, setShowErrors] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);

  const set = (p: Partial<JudgeValues>) => setV((cur) => ({ ...cur, ...p }));
  const issues = useMemo(() => judgeIssues(v), [v]);
  const pattern = v.score_type === "pattern";
  const nameMissing = showErrors && v.name.trim() === "";
  // The preview/test payload is the live form; an unparsable JSON box falls back to "no params".
  const template = useMemo(() => toInput(v), [v]);
  const genMarkers = useGenMarkers(v.generation_config_text, t("scoring:judge.issue.genConfig"));

  const applyServer = (cur: JudgeTemplate) => {
    setV(valuesFrom(cur));
    setRevision(cur.revision);
    setSaveError(null);
  };

  /** Non-blocking findings of the server's save-time check (e.g. judge.missing_gold). */
  const showWarnings = (warnings: InlineError[] | undefined) => {
    for (const w of warnings ?? []) message.warning(errorText(w));
  };

  const onFinish = async () => {
    setShowErrors(true);
    if (hasBlockingIssue(v, issues)) return;
    setSaving(true);
    setSaveError(null);
    try {
      if (!editing) {
        const created = await createJudge(toInput(v));
        const { warnings: _w, ...stored } = created;
        qc.setQueryData(qkJudge(created.id), stored);
        void qc.invalidateQueries({ queryKey: qk.judges });
        message.success(t("common:save.saved"));
        showWarnings(created.warnings);
        navigate(`/scoring/judges/${enc(created.id)}`, { replace: true });
      } else {
        await save<JudgeSaveResponse, JudgeTemplate>((rev) => updateJudge(obj.id, toInput(v, rev)), revision, {
          onReload: (cur) => {
            qc.setQueryData(qkJudge(obj.id), cur);
            applyServer(cur);
          },
          onSaved: (saved) => {
            const { warnings, ...rest } = saved;
            qc.setQueryData(qkJudge(obj.id), rest);
            showWarnings(warnings);
            void qc.invalidateQueries({ queryKey: qk.judges });
            setRevision(saved.revision);
          },
        });
      }
    } catch (e) {
      setSaveError(e);
    } finally {
      setSaving(false);
    }
  };

  const saveAsTo = obj ? `/scoring/judges/new?from=${enc(obj.id)}` : null;
  const title = readOnly
    ? t("scoring:judge.title.view")
    : editing
      ? t("scoring:judge.title.edit")
      : t("scoring:judge.title.new");

  return (
    <>
      <PageHeader
        title={
          <Space>
            <Button
              type="text"
              icon={<ArrowLeftOutlined aria-hidden />}
              aria-label={t("common:action.back")}
              onClick={() => navigate("/scoring?tab=judges")}
            />
            <span>{title}</span>
            {readOnly ? <BuiltinTags /> : null}
          </Space>
        }
        extra={saveAsTo ? <Button onClick={() => navigate(saveAsTo)}>{t("common:action.saveAs")}</Button> : null}
      />
      {readOnly ? (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={t("scoring:common.builtinNotice")}
          action={
            <Button size="small" type="primary" onClick={() => navigate(saveAsTo!)}>
              {t("common:action.saveAs")}
            </Button>
          }
        />
      ) : null}
      <div className="studio-split">
        <Card>
          <Form layout="vertical" disabled={readOnly} onFinish={() => void onFinish()}>
            {saveError ? <ErrorAlert error={saveError} /> : null}
            <Form.Item
              label={t("scoring:common.field.name")}
              htmlFor="judge-name"
              required
              validateStatus={nameMissing ? "error" : undefined}
              help={nameMissing ? t("scoring:common.nameRequired") : undefined}
            >
              <Input id="judge-name" value={v.name} maxLength={100} onChange={(e) => set({ name: e.target.value })} />
            </Form.Item>
            <Form.Item label={t("scoring:common.field.description")} htmlFor="judge-description">
              <Input.TextArea
                id="judge-description"
                value={v.description}
                autoSize={{ minRows: 2, maxRows: 5 }}
                onChange={(e) => set({ description: e.target.value })}
              />
            </Form.Item>
            <Form.Item label={t("scoring:judge.field.type")} extra={t(`scoring:judge.typeHelp.${v.score_type}`)}>
              <Segmented
                aria-label={t("scoring:judge.field.type")}
                value={v.score_type}
                disabled={readOnly}
                options={[
                  { value: "pattern", label: t("scoring:judge.type.pattern") },
                  { value: "numeric", label: t("scoring:judge.type.numeric") },
                ]}
                onChange={(x) => set({ score_type: x as JudgeValues["score_type"] })}
              />
            </Form.Item>
            <Form.Item
              label={t("scoring:judge.field.systemPrompt")}
              htmlFor="judge-system"
              extra={t("scoring:judge.field.systemPromptHelp")}
            >
              <Input.TextArea
                id="judge-system"
                value={v.system_prompt}
                autoSize={{ minRows: 1, maxRows: 6 }}
                onChange={(e) => set({ system_prompt: e.target.value })}
              />
            </Form.Item>
            <Form.Item
              label={t("scoring:judge.field.promptTemplate")}
              extra={t("scoring:judge.field.promptTemplateHelp")}
            >
              <Space size={[4, 4]} wrap style={{ marginBottom: 4 }}>
                <Typography.Text type="secondary">{t("scoring:judge.insertHint")}</Typography.Text>
                {PLACEHOLDERS.map((p) => (
                  <Button
                    key={p}
                    size="small"
                    disabled={readOnly || (p === "scale" && !pattern)}
                    aria-label={t("scoring:judge.insert", { name: `{${p}}` })}
                    title={t(`scoring:judge.placeholderHelp.${p}`)}
                    onClick={() => set({ prompt_template: `${v.prompt_template}{${p}}` })}
                  >
                    <code>{`{${p}}`}</code>
                  </Button>
                ))}
              </Space>
              <CodeEditor
                language="text"
                ariaLabel={t("scoring:judge.field.promptTemplate")}
                value={v.prompt_template}
                readOnly={readOnly}
                minHeight="180px"
                onChange={(x) => set({ prompt_template: x })}
              />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {t("scoring:judge.field.questionNote")}
              </Typography.Text>
              {issues.missingPred ? (
                <Alert
                  type="error"
                  showIcon
                  role="alert"
                  style={{ marginTop: 8 }}
                  message={t("scoring:judge.issue.missingPred")}
                />
              ) : null}
              {issues.missingGold ? (
                <Alert
                  type="warning"
                  showIcon
                  style={{ marginTop: 8 }}
                  message={t("scoring:judge.issue.missingGold")}
                />
              ) : null}
              {issues.missingScale ? (
                <Alert
                  type="warning"
                  showIcon
                  style={{ marginTop: 8 }}
                  message={t("scoring:judge.issue.missingScale")}
                />
              ) : null}
            </Form.Item>
            {pattern ? (
              <Form.Item label={t("scoring:judge.field.scale")} extra={t("scoring:judge.field.scaleHelp")}>
                <ScaleTable
                  value={v.labels}
                  onChange={(labels) => set({ labels })}
                  issues={issues.labelRows}
                  countIssue={issues.labelCount}
                  disabled={readOnly}
                />
              </Form.Item>
            ) : (
              <Alert type="info" showIcon style={{ marginBottom: 24 }} message={t("scoring:judge.numericNote")} />
            )}
            <Form.Item
              label={t("scoring:judge.field.requiresReference")}
              extra={t("scoring:judge.field.requiresReferenceHelp")}
            >
              <Switch
                aria-label={t("scoring:judge.field.requiresReference")}
                checked={v.requires_reference}
                disabled={readOnly}
                onChange={(x) => set({ requires_reference: x })}
              />
            </Form.Item>
            <Form.Item label={t("scoring:judge.field.model")} extra={t("scoring:judge.field.modelHelp")}>
              <ModelPicker
                allowClear
                ariaLabel={t("scoring:judge.field.model")}
                value={v.default_judge_model}
                onChange={(m) => set({ default_judge_model: m })}
              />
            </Form.Item>
            <Form.Item
              label={t("scoring:judge.field.generation")}
              extra={t("scoring:judge.field.generationHelp")}
              validateStatus={issues.genConfig ? "error" : undefined}
              help={issues.genConfig ? t("scoring:judge.issue.genConfig") : undefined}
            >
              <CodeEditor
                language="json"
                ariaLabel={t("scoring:judge.field.generation")}
                value={v.generation_config_text}
                readOnly={readOnly}
                minHeight="80px"
                markers={genMarkers}
                onChange={(x) => set({ generation_config_text: x })}
              />
            </Form.Item>
            <Space size={16} align="start" wrap>
              <Form.Item
                label={t("scoring:judge.field.repeats")}
                htmlFor="judge-repeats"
                extra={t("scoring:judge.field.repeatsHelp")}
              >
                <InputNumber
                  id="judge-repeats"
                  min={1}
                  max={10}
                  precision={0}
                  value={v.repeats}
                  onChange={(x) => set({ repeats: typeof x === "number" ? x : 1 })}
                />
              </Form.Item>
              <Form.Item
                label={t("scoring:judge.field.aggregation")}
                htmlFor="judge-aggregation"
                extra={t("scoring:judge.field.aggregationHelp")}
              >
                <Select
                  id="judge-aggregation"
                  style={{ width: 160 }}
                  value={v.aggregation}
                  options={AGGREGATIONS.map((a) => ({ value: a, label: t(`scoring:judge.aggregation.${a}`) }))}
                  onChange={(a) => set({ aggregation: a })}
                />
              </Form.Item>
            </Space>
            {readOnly ? null : (
              <div>
                <Button type="primary" htmlType="submit" loading={saving}>
                  {t("common:action.save")}
                </Button>
              </div>
            )}
          </Form>
        </Card>
        <Card>
          <Tabs
            items={[
              {
                key: "preview",
                label: t("scoring:judge.preview.title"),
                children: <JudgePreviewPanel template={template} />,
              },
              {
                key: "test",
                label: t("scoring:judge.test.title"),
                children: <JudgeTryoutPanel template={template} recommended={v.default_judge_model} />,
              },
            ]}
          />
        </Card>
      </div>
    </>
  );
}

/** Marks the JSON box (line 1) when the generation params do not parse to an object. */
function useGenMarkers(text: string, message: string) {
  const valid = parseGenConfig(text).valid;
  return useMemo(() => (valid ? [] : [{ line: 1, message }]), [valid, message]);
}
