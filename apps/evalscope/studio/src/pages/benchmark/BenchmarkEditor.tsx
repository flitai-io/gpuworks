import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Space, Steps } from "antd";
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";
import { createBenchmark, updateBenchmark } from "../../api/endpoints/custom";
import { StudioApiError } from "../../api/client";
import { qk, useBenchmark, useInfo, useLegacyDatasets, useMetricsCatalog } from "../../api/hooks/queries";
import type { CustomBenchmark, ErrorDetail, PreviewRequest, UploadResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageHeader, PageSkeleton } from "../../components/misc";
import { useSaveWithConflict } from "../../components/revision";
import { BenchmarkRows } from "./BenchmarkRows";
import { MappingForm } from "./MappingForm";
import { MappingPreview } from "./MappingPreview";
import {
  NAME_RE,
  buildInput,
  buildMapping,
  buildPrompt,
  formFromBenchmark,
  formFromSuggestion,
  hasScoring,
  mappingProblems,
  slugName,
  switchKind,
  templateColumns,
  type EditorForm,
  emptyForm,
} from "./model";
import { StepFiles } from "./StepFiles";
import { StepSave, type SaveProblem } from "./StepSave";
import { StepScoring } from "./StepScoring";
import { usePreview } from "./usePreview";

const STEP_KEYS = ["files", "mapping", "scoring", "save"] as const;

export default function BenchmarkEditor() {
  const { name } = useParams();
  return <Editor key={name ?? "new"} editName={name && name !== "new" ? name : undefined} />;
}

function Editor({ editName }: { editName?: string }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const saveWithConflict = useSaveWithConflict();
  const [sp, setSp] = useSearchParams();
  const legacyName = sp.get("legacy");

  const benchQuery = useBenchmark(editName);
  const bench = benchQuery.data;
  const metricsCatalog = useMetricsCatalog();
  const info = useInfo();
  const legacyList = useLegacyDatasets(!!legacyName && info.data?.features.legacy_custom_datasets === true);
  const legacy = legacyList.data?.datasets.find((d) => d.name === legacyName) ?? null;

  const [form, setForm] = useState<EditorForm>(emptyForm);
  const [upload, setUpload] = useState<UploadResponse | null>(null);
  const [removed, setRemoved] = useState<string[]>([]);
  const [name, setName] = useState("");
  const [attempted, setAttempted] = useState(false);
  const [nameError, setNameError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState<unknown>(null);
  const [serverErrors, setServerErrors] = useState<ErrorDetail[]>([]);
  const [visited, setVisited] = useState(1);
  const loaded = useRef<string | null>(null);

  // Edit mode: prefill once the benchmark arrives.
  useEffect(() => {
    if (bench && loaded.current !== bench.name) {
      loaded.current = bench.name;
      setForm(formFromBenchmark(bench));
      setName(bench.name);
    }
  }, [bench]);

  const mode: "new" | "edit" = editName ? "edit" : "new";
  const maxStep = mode === "edit" ? 4 : upload ? Math.max(visited, 2) : 1;
  const stepParam = Number(sp.get("step") ?? "1");
  const step = Math.min(Math.max(Number.isInteger(stepParam) ? stepParam : 1, 1), mode === "new" && !upload ? 1 : 4);
  const goStep = (s: number) => {
    setVisited((v) => Math.max(v, s));
    setSp(
      (prev) => {
        const n = new URLSearchParams(prev);
        n.set("step", String(s));
        return n;
      },
      { replace: true },
    );
  };

  // Column names offered by the dropdowns.
  const columnNames = useMemo(() => {
    const names = new Set<string>(upload?.columns.map((c) => c.name) ?? []);
    // Edit mode: the saved files' columns (GET /benchmarks/{name}), then whatever the mapping names.
    for (const c of bench?.columns ?? []) names.add(c.name);
    if (mode === "edit" || !upload) {
      const m = buildMapping(form);
      const refs = [
        m.input && ("field" in m.input ? m.input.field : ""),
        ...(m.input && "template" in m.input ? templateColumns(m.input.template) : []),
        m.reference?.field,
        m.system && "field" in m.system ? m.system.field : "",
        ...(m.choices ? ("fields" in m.choices ? m.choices.fields : [m.choices.field]) : []),
        m.answer?.field,
        m.id?.field,
        m.subset?.field,
        ...(m.keep_fields ?? []),
        m.messages?.field,
        m.tools?.field,
        m.tool_calls?.field,
        m.should_call?.field,
      ];
      for (const r of refs) if (r) names.add(r);
    }
    return [...names];
  }, [upload, form, mode, bench]);

  const problems = mappingProblems(form);
  const previewReady = problems.length === 0 && (mode === "edit" || !!upload);
  const previewRequest = useMemo<PreviewRequest | null>(() => {
    if (!previewReady) return null;
    return {
      ...(upload ? { upload_id: upload.upload_id } : {}),
      ...(editName ? { name: editName } : {}),
      ...(editName && removed.length ? { remove_files: removed } : {}),
      kind: form.kind,
      mapping: buildMapping(form),
      prompt: buildPrompt(form),
      limit: 5,
    };
  }, [previewReady, upload, editName, removed, form]);
  const preview = usePreview(previewRequest);
  const waiting = !previewReady
    ? mode === "new" && !upload
      ? t("benchmark:preview.needUpload")
      : t("benchmark:preview.needSlots", {
          slots: problems
            .map((p) =>
              ["messages", "tools", "toolCalls"].includes(p)
                ? t(`structured:slot.${p}`)
                : t(`benchmark:mapping.slot.${p}`),
            )
            .join("、"),
        })
    : null;

  const patch = (p: Partial<EditorForm>) => {
    setServerErrors([]);
    setForm((f) => ({ ...f, ...p }));
  };

  function onKind(kind: EditorForm["kind"]) {
    setForm((f) => {
      const nf = switchKind(f, kind, columnNames);
      const catalog = metricsCatalog.data?.items;
      if (catalog)
        nf.metrics = nf.metrics.filter((m) => catalog.find((c) => c.name === m)?.applies_to.includes(kind) ?? true);
      return nf;
    });
  }

  function onUploaded(up: UploadResponse) {
    setUpload(up);
    if (mode === "new") {
      const base = up.files[0]?.name.replace(/\.[^.]+$/, "") ?? "";
      setForm((f) => {
        const nf = formFromSuggestion(f, up);
        if (!nf.displayName) nf.displayName = base;
        return nf;
      });
      setName((n) => n || slugName(up.files[0]?.name ?? ""));
    }
  }

  const saveProblems: SaveProblem[] = [];
  if (mode === "new" && !upload) saveProblems.push("upload");
  if (problems.length) saveProblems.push("mapping");
  if (!hasScoring(form)) saveProblems.push("scoring");
  const nameInvalid = mode === "new" && !NAME_RE.test(name);
  if (nameInvalid) saveProblems.push("name");
  const shownNameError =
    nameError ??
    (mode === "new" && name && nameInvalid
      ? t("benchmark:save.nameInvalid")
      : attempted && nameInvalid
        ? t("benchmark:save.nameRequired")
        : null);

  function applySaved(saved: CustomBenchmark) {
    qc.setQueryData(qk.benchmark(saved.name), saved);
    void qc.invalidateQueries({ queryKey: qk.benchmarks });
    void qc.invalidateQueries({ queryKey: ["catalog"] });
    if (saved.materialized.ok) {
      const rows = Object.values(saved.materialized.subsets).reduce((a, b) => a + b, 0);
      message.success(
        t("benchmark:save.materializedOk", { rows, subsets: Object.keys(saved.materialized.subsets).length }),
      );
    } else {
      message.warning(t("benchmark:save.materializedFailed", { count: saved.materialized.error_count }));
    }
  }

  function onSaveError(e: unknown) {
    setSaveError(e);
    if (e instanceof StudioApiError) {
      if (e.code === "studio.already_exists") setNameError(t("benchmark:save.nameTaken"));
      if (e.code === "benchmark.mapping_invalid") setServerErrors(e.details);
    }
  }

  async function onSave() {
    setAttempted(true);
    setSaveError(null);
    setNameError(null);
    if (saveProblems.length) return;
    const body = buildInput(form);
    if (!body.display_name) body.display_name = name;
    setSaving(true);
    try {
      if (mode === "new") {
        const created = await createBenchmark({ ...body, name, upload_id: upload!.upload_id });
        applySaved(created);
        navigate(`/datasets/benchmarks/${encodeURIComponent(created.name)}?step=4`);
      } else if (bench) {
        const saved = await saveWithConflict<CustomBenchmark, CustomBenchmark>(
          (rev) =>
            updateBenchmark(bench.name, {
              ...body,
              ...(upload ? { upload_id: upload.upload_id } : {}),
              ...(removed.length ? { remove_files: removed } : {}),
              revision: rev,
            }),
          bench.revision,
          {
            onReload: (cur) => {
              qc.setQueryData(qk.benchmark(cur.name), cur);
              setForm(formFromBenchmark(cur));
              setUpload(null);
              setRemoved([]);
            },
          },
        );
        if (saved) {
          applySaved(saved);
          setUpload(null);
          setRemoved([]);
        }
      }
    } catch (e) {
      onSaveError(e);
    } finally {
      setSaving(false);
    }
  }

  if (editName && benchQuery.isLoading) return <PageSkeleton />;
  if (editName && benchQuery.error)
    return (
      <>
        <PageHeader title={t("benchmark:title.edit", { name: editName })} />
        <ErrorAlert error={benchQuery.error} onRetry={() => void benchQuery.refetch()} />
      </>
    );

  const titleName = bench ? bench.display_name || bench.name : "";
  return (
    <div>
      <PageHeader
        title={mode === "new" ? t("benchmark:title.new") : t("benchmark:title.edit", { name: titleName })}
        sub={mode === "edit" && bench ? <code>{bench.registry_name}</code> : undefined}
        extra={
          <>
            {mode === "edit" && bench ? (
              <Button onClick={() => navigate(`/new?benchmark=custom:${encodeURIComponent(bench.name)}`)}>
                {t("benchmark:actions.evaluate")}
              </Button>
            ) : null}
            <Button onClick={() => navigate("/datasets")}>{t("benchmark:actions.backToList")}</Button>
          </>
        }
      />
      <Card size="small" style={{ marginBottom: 16 }}>
        <Steps
          size="small"
          current={step - 1}
          onChange={(i) => i + 1 <= maxStep && goStep(i + 1)}
          items={STEP_KEYS.map((k, i) => ({
            title: t(`benchmark:steps.${k}`),
            disabled: i + 1 > maxStep,
          }))}
        />
      </Card>

      {step === 1 ? (
        <StepFiles
          bench={bench}
          upload={upload}
          removed={removed}
          onToggleRemove={(n) => setRemoved((r) => (r.includes(n) ? r.filter((x) => x !== n) : [...r, n]))}
          onUploaded={onUploaded}
          legacy={legacy}
          legacyName={legacyName}
        />
      ) : null}

      {step === 2 ? (
        <div className="studio-split">
          <Card size="small" title={t("benchmark:mapping.title")} style={{ alignSelf: "start" }}>
            <MappingForm
              form={form}
              columns={columnNames}
              known={!!upload}
              serverErrors={serverErrors}
              onChange={patch}
              onKind={onKind}
            />
          </Card>
          <MappingPreview state={preview} waiting={waiting} />
        </div>
      ) : null}

      {step === 3 ? (
        <StepScoring form={form} onChange={patch} preview={preview} previewWaiting={!previewReady} />
      ) : null}

      {step === 4 ? (
        <Space direction="vertical" size={16} style={{ width: "100%" }}>
          <StepSave
            mode={mode}
            name={name}
            onName={(v) => {
              setName(v);
              setNameError(null);
            }}
            nameError={shownNameError}
            form={form}
            onChange={patch}
            preview={preview}
            bench={bench}
            problems={attempted ? saveProblems.filter((p) => p !== "name") : []}
            onGoStep={goStep}
            saving={saving}
            saveError={saveError}
            onSave={() => void onSave()}
          />
          {mode === "edit" && bench ? (
            <BenchmarkRows
              name={bench.name}
              subsets={Object.keys(bench.materialized.subsets)}
              revision={bench.revision}
            />
          ) : null}
        </Space>
      ) : null}

      <div style={{ display: "flex", justifyContent: "space-between", marginTop: 16 }}>
        <Button disabled={step === 1} onClick={() => goStep(step - 1)}>
          {t("common:action.prev")}
        </Button>
        {step < 4 ? (
          <Button type="primary" disabled={mode === "new" && !upload} onClick={() => goStep(step + 1)}>
            {t("common:action.next")}
          </Button>
        ) : (
          <span />
        )}
      </div>
    </div>
  );
}
