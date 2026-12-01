import { App, Button, Card, Drawer, Space, Steps } from "antd";
import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate, useSearchParams } from "react-router-dom";
import { StudioApiError } from "../../api/client";
import { getTemplate } from "../../api/endpoints/library";
import { createTasks } from "../../api/endpoints/tasks";
import { useEndpoints, useInfo, useInvalidateTasks, useModels, useSuites } from "../../api/hooks/queries";
import type { ModelRef, StudioTaskSpec, Suite } from "../../api/types";
import { useApiKeyPrompt } from "../../components/ApiKeyPrompt";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageHeader } from "../../components/misc";
import { TaskSpecForm } from "../../components/spec/TaskSpecForm";
import { pickLocale } from "../../utils/locale";
import { applySuite, emptySpec, perRunEndpointIds } from "../../utils/spec";
import { useCompile } from "../../utils/hooks";
import { endpointIdsOf } from "../../utils/resume";
import { ConfirmStep } from "./ConfirmStep";
import { ModelStep } from "./ModelStep";
import { MY_DATASETS, SuiteStep } from "./SuiteStep";

function autoName(spec: StudioTaskSpec, suite: Suite | undefined): string {
  const model = spec.model?.model.split("/").pop() ?? "";
  return [model, suite ? pickLocale(suite.name) : ""].filter(Boolean).join(" ");
}

export default function NewEvalWizard() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const navigate = useNavigate();
  const [params] = useSearchParams();
  const info = useInfo();
  const models = useModels();
  const suites = useSuites();
  const endpoints = useEndpoints();
  const invalidate = useInvalidateTasks();
  const [keyPrompt, askKeys] = useApiKeyPrompt();

  const [step, setStep] = useState(0);
  const [spec, setSpec] = useState<StudioTaskSpec>(() => emptySpec(null));
  const [customRefs, setCustomRefs] = useState<string[]>([]);
  const [advanced, setAdvanced] = useState(false);
  const [submitting, setSubmitting] = useState<"start" | "draft" | null>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);
  const [fromError, setFromError] = useState<unknown>(null);
  const nameTouched = useRef(false);
  const initDone = useRef(false);

  // Defaults from /info once known (only if the user has not edited params yet).
  useEffect(() => {
    if (info.data && !initDone.current)
      setSpec((s) => ({ ...emptySpec(info.data), ...s, params: emptySpec(info.data).params }));
  }, [info.data]);

  // Deep links: ?model= (platform "evaluate this model"), ?suite=, ?benchmark=custom:x, ?from=tp_…
  useEffect(() => {
    if (initDone.current || !suites.data || !info.data) return;
    initDone.current = true;
    const from = params.get("from");
    if (from) {
      getTemplate(from)
        .then((tp) => {
          nameTouched.current = true;
          setSpec(tp.spec);
          if (tp.spec.suite_id === MY_DATASETS) setCustomRefs(tp.spec.benchmarks.map((b) => b.ref));
          setStep(2);
        })
        .catch(setFromError);
      return;
    }
    const model = params.get("model");
    const suiteParam = params.get("suite");
    const bench = params.get("benchmark");
    setSpec((s) => {
      let next = { ...s };
      if (model) next.model = { source: "platform", model };
      const suite =
        suites.data.items.find((x) => x.id === suiteParam || x.id === `builtin:${suiteParam}`) ??
        (bench ? suites.data.items.find((x) => x.id === MY_DATASETS) : undefined);
      if (suite) next = applySuite(next, suite, info.data);
      if (bench) {
        next.benchmarks = [{ ref: bench, args: {} }];
        setCustomRefs([bench]);
      }
      return next;
    });
    if (model && (suiteParam || bench)) setStep(2);
    else if (model) setStep(1);
  }, [params, suites.data, info.data]);

  // A single platform model is preselected (design §5), whatever the external endpoints list.
  useEffect(() => {
    if (spec.model || params.get("model") || params.get("from")) return;
    const platform = models.data?.groups.filter((g) => g.source === "platform").flatMap((g) => g.models) ?? [];
    if (platform.length === 1) setSpec((s) => ({ ...s, model: platform[0].ref }));
  }, [models.data, spec.model, params]);

  const suite = suites.data?.items.find((s) => s.id === spec.suite_id);
  useEffect(() => {
    if (!nameTouched.current) setSpec((s) => ({ ...s, name: autoName(s, suite) }));
  }, [spec.model, suite]);

  const compileQ = useCompile(step === 2 ? spec : null);

  const canNext = useMemo(() => {
    if (step === 0) return !!spec.model?.model;
    if (step === 1) return spec.benchmarks.length > 0;
    return true;
  }, [step, spec]);

  const selectSuite = (s: Suite) => {
    const next = applySuite(spec, s, info.data);
    if (s.id === MY_DATASETS) next.benchmarks = customRefs.map((ref) => ({ ref, args: {} }));
    setSpec(next);
  };

  const submit = async (start: boolean) => {
    setSubmitError(null);
    setSubmitting(start ? "start" : "draft");
    try {
      if (!start) {
        const res = await createTasks({ spec, api_keys: {}, start: false });
        message.success(t("wizard:submit.draftSaved"));
        navigate(`/templates/${res.draft_id}`);
        return;
      }
      const refs: (ModelRef | null)[] = [spec.model, spec.scoring.judge?.model ?? null];
      let keys: Record<string, string> = {};
      const ids = perRunEndpointIds(refs, endpoints.data?.items);
      if (ids.length) {
        const k = await askKeys(ids);
        if (!k) return;
        keys = k;
      }
      let res;
      try {
        res = await createTasks({ spec, api_keys: keys, start: true });
      } catch (e) {
        // The judge template's default model may also need a per-run key.
        if (e instanceof StudioApiError && e.code === "task.api_key_required") {
          const more = await askKeys(endpointIdsOf(e.params));
          if (!more) return;
          res = await createTasks({ spec, api_keys: { ...keys, ...more }, start: true });
        } else throw e;
      }
      invalidate();
      message.success(t("wizard:submit.started"));
      navigate(`/tasks/${res.tasks[0].task_id}`);
    } catch (e) {
      setSubmitError(e);
    } finally {
      setSubmitting(null);
    }
  };

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    if (e.key !== "Enter" || e.defaultPrevented) return;
    const el = e.target as HTMLElement;
    if (
      el.tagName === "TEXTAREA" ||
      el.tagName === "BUTTON" ||
      el.closest(".ant-select") ||
      el.closest(".ant-drawer") ||
      el.closest(".ant-modal")
    )
      return;
    if (step < 2 && canNext) {
      e.preventDefault();
      setStep(step + 1);
    }
  };

  const steps = [
    { title: t("wizard:steps.model") },
    { title: t("wizard:steps.suite") },
    { title: t("wizard:steps.confirm") },
  ];

  return (
    <div onKeyDown={onKeyDown}>
      {keyPrompt}
      <PageHeader title={t("wizard:title")} sub={t("wizard:subtitle")} />
      <Card>
        <Steps
          current={step}
          items={steps.map((s, i) => ({ ...s, disabled: i > step }))}
          onChange={(i) => i < step && setStep(i)}
          style={{ marginBottom: 24 }}
          size="small"
          responsive
        />
        {fromError ? <ErrorAlert error={fromError} /> : null}
        <section aria-label={steps[step].title}>
          {step === 0 ? (
            <ModelStep
              value={spec.model}
              onChange={(m) => {
                setSpec((s) => ({ ...s, model: m }));
              }}
            />
          ) : null}
          {step === 1 ? (
            <SuiteStep
              suiteId={spec.suite_id}
              customRefs={customRefs}
              model={spec.model}
              onSelect={selectSuite}
              onCustomRefs={(refs) => {
                setCustomRefs(refs);
                setSpec((s) => ({ ...s, benchmarks: refs.map((ref) => ({ ref, args: {} })) }));
              }}
            />
          ) : null}
          {step === 2 ? (
            <ConfirmStep
              spec={spec}
              onChange={(s) => {
                if (s.name !== spec.name) nameTouched.current = true;
                setSpec(s);
              }}
              compile={compileQ.data}
              compileError={compileQ.error}
              compiling={compileQ.isFetching}
              onAdvanced={() => setAdvanced(true)}
            />
          ) : null}
        </section>
        {submitError ? (
          <div style={{ marginTop: 16 }}>
            <ErrorAlert error={submitError} />
          </div>
        ) : null}
        <Space style={{ marginTop: 24, justifyContent: "space-between", width: "100%" }} wrap>
          <Button disabled={step === 0} onClick={() => setStep(step - 1)}>
            {t("common:action.prev")}
          </Button>
          <Space wrap>
            {step === 2 ? (
              <>
                <Button loading={submitting === "draft"} onClick={() => void submit(false)}>
                  {t("wizard:submit.saveDraft")}
                </Button>
                <Button
                  type="primary"
                  loading={submitting === "start"}
                  disabled={!!compileQ.data && !compileQ.data.ok}
                  onClick={() => void submit(true)}
                >
                  {t("wizard:submit.start")}
                </Button>
              </>
            ) : (
              <Button type="primary" disabled={!canNext} onClick={() => setStep(step + 1)}>
                {t("common:action.next")}
              </Button>
            )}
          </Space>
        </Space>
      </Card>
      <Drawer
        open={advanced}
        onClose={() => setAdvanced(false)}
        title={t("wizard:confirm.advanced")}
        width={Math.min(860, typeof window !== "undefined" ? window.innerWidth : 860)}
      >
        <TaskSpecForm
          spec={spec}
          idPrefix="wizard-adv"
          onChange={(s) => {
            if (s.name !== spec.name) nameTouched.current = true;
            setSpec(s);
          }}
        />
      </Drawer>
    </div>
  );
}
