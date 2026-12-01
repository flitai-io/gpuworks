import { CheckCircleOutlined, CloseCircleOutlined, LoadingOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Grid, Input, Modal, Segmented, Space, Tag, Typography } from "antd";
import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useParams } from "react-router-dom";
import { createTemplate, updateTemplate } from "../../api/endpoints/library";
import { createTasks } from "../../api/endpoints/tasks";
import { useInfo, useInvalidateTasks, useTemplate } from "../../api/hooks/queries";
import type { BatchSpec, StudioTaskSpec, Template, TemplateKind } from "../../api/types";
import { useApiKeyPrompt } from "../../components/ApiKeyPrompt";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ToolSupportCheck } from "../../components/structured/ToolSupportCheck";
import { PageHeader, PageSkeleton } from "../../components/misc";
import { useSaveWithConflict } from "../../components/revision";
import { TaskLengthSummary } from "../../components/preview/TaskLengthSummary";
import { TaskSpecForm } from "../../components/spec/TaskSpecForm";
import { useCompile } from "../../utils/hooks";
import { emptySpec, overriddenParams, removeOverride } from "../../utils/spec";
import { withKeys } from "../tasks/taskActions";
import { BATCH_LIMIT, BatchSection, batchCount } from "./BatchSection";
import { YamlPane } from "./YamlPane";

type View = "form" | "yaml" | "split";

export default function TaskSpecEditor() {
  const { t } = useTranslation();
  const { id = "new" } = useParams();
  const isNew = id === "new";
  const navigate = useNavigate();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const screens = Grid.useBreakpoint();
  const info = useInfo();
  const tpl = useTemplate(isNew ? undefined : id);
  const save = useSaveWithConflict();
  const invalidateTasks = useInvalidateTasks();
  const [keyPrompt, askKeys] = useApiKeyPrompt();

  const [name, setName] = useState("");
  const [kind, setKind] = useState<TemplateKind>("template");
  const [spec, setSpec] = useState<StudioTaskSpec | null>(isNew ? emptySpec(null) : null);
  const [batch, setBatch] = useState<BatchSpec | null>(null);
  const [revision, setRevision] = useState<number | undefined>(undefined);
  const [view, setView] = useState<View>("split");
  const [busy, setBusy] = useState<"save" | "saveAs" | "run" | null>(null);
  const [actionError, setActionError] = useState<unknown>(null);
  const [saveAsOpen, setSaveAsOpen] = useState(false);
  const [saveAsName, setSaveAsName] = useState("");

  const load = useCallback((x: Template) => {
    setName(x.name);
    setKind(x.kind);
    setSpec(x.spec);
    setBatch(x.batch ?? null);
    setRevision(x.revision);
  }, []);

  useEffect(() => {
    if (tpl.data) load(tpl.data);
  }, [tpl.data, load]);
  useEffect(() => {
    if (isNew && info.data) setSpec((s) => (s && !s.model && !s.benchmarks.length ? emptySpec(info.data) : s));
  }, [isNew, info.data]);

  const compile = useCompile(spec, 500);
  const overridden = useMemo(() => overriddenParams(spec?.task_config_overrides ?? {}), [spec]);
  const onOverrides = useCallback(
    (o: Record<string, unknown>) => setSpec((s) => (s ? { ...s, task_config_overrides: o } : s)),
    [],
  );

  if (!isNew && tpl.isLoading) return <PageSkeleton />;
  if (!isNew && tpl.isError) return <ErrorAlert error={tpl.error} onRetry={() => void tpl.refetch()} />;
  if (!spec) return <PageSkeleton />;

  const narrow = screens.lg === false;
  const effectiveView: View = narrow && view === "split" ? "form" : view;
  const n = batchCount(batch);

  const body = (k: TemplateKind, nm: string) => ({
    kind: k,
    name: nm,
    description: tpl.data?.description ?? "",
    spec,
    batch,
  });

  const doSave = async () => {
    if (!name.trim()) {
      message.error(t("templates:editor.nameRequired"));
      return;
    }
    setBusy("save");
    setActionError(null);
    try {
      if (isNew) {
        const created = await createTemplate(body(kind, name.trim()));
        message.success(t("common:save.saved"));
        void qc.invalidateQueries({ queryKey: ["templates"] });
        navigate(`/templates/${created.id}`, { replace: true });
      } else {
        await save<Template, Template>(
          (rev) => updateTemplate(id, { ...body(kind, name.trim()), revision: rev }),
          revision,
          {
            onReload: (cur) => load(cur),
            onSaved: (v) => {
              setRevision(v.revision);
              void qc.invalidateQueries({ queryKey: ["templates"] });
              qc.setQueryData(["template", id], v);
            },
          },
        );
      }
    } catch (e) {
      setActionError(e);
    } finally {
      setBusy(null);
    }
  };

  const doSaveAs = async () => {
    if (!saveAsName.trim()) return;
    setBusy("saveAs");
    try {
      const created = await createTemplate(body("template", saveAsName.trim()));
      setSaveAsOpen(false);
      message.success(t("common:save.saved"));
      void qc.invalidateQueries({ queryKey: ["templates"] });
      navigate(`/templates/${created.id}`);
    } catch (e) {
      message.error(errorText(e));
    } finally {
      setBusy(null);
    }
  };

  const doRun = async () => {
    setBusy("run");
    setActionError(null);
    try {
      const res = await withKeys(
        (keys) =>
          createTasks({
            spec: { ...spec, name: spec.name || name },
            ...(batch ? { batch } : {}),
            api_keys: keys,
            start: true,
          }),
        askKeys,
      );
      if (!res) return;
      invalidateTasks();
      message.success(t("templates:editor.created", { count: res.tasks.length }));
      navigate(res.tasks.length > 1 ? `/tasks?batch=${res.batch_id}` : `/tasks/${res.tasks[0].task_id}`);
    } catch (e) {
      setActionError(e);
    } finally {
      setBusy(null);
    }
  };

  const c = compile.data;
  const status =
    compile.isFetching && !c ? (
      <Tag icon={<LoadingOutlined aria-hidden />}>{t("templates:editor.validating")}</Tag>
    ) : c ? (
      c.ok ? (
        <Tag color="success" icon={<CheckCircleOutlined aria-hidden />}>
          {t("templates:editor.valid")}
        </Tag>
      ) : (
        <Tag color="error" icon={<CloseCircleOutlined aria-hidden />}>
          {t("templates:editor.invalid", { count: c.errors.length })}
        </Tag>
      )
    ) : null;

  const form = (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      <TaskSpecForm
        spec={spec}
        onChange={setSpec}
        overridden={overridden}
        onRevertOverride={(path) =>
          setSpec({ ...spec, task_config_overrides: removeOverride(spec.task_config_overrides, path) })
        }
        idPrefix="tpl"
      />
      <BatchSection batch={batch} spec={spec} onChange={setBatch} />
      <TaskLengthSummary spec={spec} />
    </Space>
  );
  const yamlPane = <YamlPane spec={spec} compiledYaml={c?.task_config_yaml} onOverrides={onOverrides} />;

  return (
    <>
      {keyPrompt}
      <PageHeader
        title={isNew ? t("templates:editor.newTitle") : t("templates:editor.title")}
        sub={
          <Space wrap>
            {status}
            {c ? (
              <Typography.Text type="secondary">
                {t("templates:editor.samples", { count: c.estimate.samples })}
              </Typography.Text>
            ) : null}
            {kind === "draft" ? <Tag>{t("templates:kind.draft")}</Tag> : null}
          </Space>
        }
        extra={
          <>
            <Button
              onClick={() => {
                setSaveAsName(`${name} (2)`);
                setSaveAsOpen(true);
              }}
            >
              {t("common:action.saveAs")}
            </Button>
            {kind === "draft" ? (
              <Button onClick={() => setKind("template")}>{t("templates:editor.promote")}</Button>
            ) : null}
            <Button loading={busy === "save"} onClick={() => void doSave()}>
              {t("common:action.save")}
            </Button>
            <Button
              type="primary"
              loading={busy === "run"}
              disabled={(c && !c.ok) || (!!batch && (n === 0 || n > BATCH_LIMIT))}
              onClick={() => void doRun()}
            >
              {batch ? t("templates:editor.createBatch", { count: n }) : t("templates:editor.createTask")}
            </Button>
          </>
        }
      />
      <Card size="small" style={{ marginBottom: 16 }}>
        <Space wrap style={{ width: "100%", justifyContent: "space-between" }}>
          <Input
            aria-label={t("templates:editor.name")}
            placeholder={t("templates:editor.name")}
            value={name}
            onChange={(e) => setName(e.target.value)}
            style={{ width: 360, maxWidth: "100%" }}
          />
          <Segmented
            value={effectiveView}
            onChange={(v) => setView(v as View)}
            options={[
              { label: t("templates:view.form"), value: "form" },
              { label: t("templates:view.yaml"), value: "yaml" },
              ...(narrow ? [] : [{ label: t("templates:view.split"), value: "split" }]),
            ]}
            aria-label={t("templates:view.label")}
          />
        </Space>
        {c && !c.ok ? (
          <ul style={{ margin: "8px 0 0", paddingInlineStart: 18, color: "var(--ant-color-error)" }}>
            {c.errors.map((e, i) => (
              <li key={i}>{errorText(e)}</li>
            ))}
          </ul>
        ) : null}
        {c?.warnings.length ? (
          <ul style={{ margin: "8px 0 0", paddingInlineStart: 18, color: "var(--ant-color-warning-text)" }}>
            {c.warnings.map((e, i) => (
              <li key={i}>{errorText(e)}</li>
            ))}
          </ul>
        ) : null}
      </Card>
      {actionError ? <ErrorAlert error={actionError} /> : null}
      {spec ? (
        <div style={{ marginBottom: 16 }}>
          <ToolSupportCheck spec={spec} />
        </div>
      ) : null}
      {effectiveView === "split" ? (
        <div className="studio-split">
          {form}
          <div>{yamlPane}</div>
        </div>
      ) : effectiveView === "form" ? (
        form
      ) : (
        yamlPane
      )}
      <Modal
        open={saveAsOpen}
        title={t("common:action.saveAs")}
        onCancel={() => setSaveAsOpen(false)}
        onOk={() => void doSaveAs()}
        confirmLoading={busy === "saveAs"}
        okButtonProps={{ disabled: !saveAsName.trim() }}
      >
        <Input
          aria-label={t("templates:editor.name")}
          value={saveAsName}
          onChange={(e) => setSaveAsName(e.target.value)}
          onPressEnter={() => void doSaveAs()}
        />
      </Modal>
    </>
  );
}
