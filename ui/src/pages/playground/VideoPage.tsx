import { useExampleInput } from "./exampleInput";
import UnsupportedModel from "./UnsupportedModel";
import RequestDrawer from "./RequestDrawer";
import { composeRequest, declaredValues } from "./compose";
import InputsForm from "./InputsForm";
import { useEffect, useMemo, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import EmptyState from "../../components/EmptyState";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { message } from "../../ui-kit/feedback";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Progress } from "../../ui-kit/Progress";
import { invokeOperation, retrieveAsync } from "./api";
import { modelsForOperation, operationOf } from "./operations";
import type { PlaygroundCatalog } from "./types";

export default function VideoPage({ catalog }: { catalog: PlaygroundCatalog }) {
  const { t } = useTranslation("playground");
  const [search, setSearch] = useSearchParams();
  const models = useMemo(() => modelsForOperation(catalog.models, "openai.video.generate"), [catalog.models]);
  const requested = search.get("model") || "";
  const modelID = requested || models[0]?.id || "";
  const operation = operationOf(models.find((model) => model.id === modelID), "openai.video.generate");
  const [prompt, setPrompt] = useExampleInput(operation?.example_input?.prompt, "A sunrise over mountains");
  const secondsInput = useRef<HTMLInputElement>(null);
  const [incomplete, setIncomplete] = useState(false);
  const [seconds, setSeconds] = useState<number | null>(4);
  const effectiveSeconds = seconds && seconds >= 1 ? Math.min(60, seconds) : 4;
  const [job, setJob] = useState<Record<string, unknown>>();
  const [videoURL, setVideoURL] = useState("");
  const [inputValues, setInputValues] = useState<Record<string, unknown>>({});
  const [loading, setLoading] = useState(false);
  const abortRef = useRef<AbortController>(undefined);

  useEffect(() => {
    if (!modelID || requested === modelID) return;
    const next = new URLSearchParams(search); next.set("model", modelID); setSearch(next, { replace: true });
  }, [modelID, requested, search, setSearch]);
  useEffect(() => () => { abortRef.current?.abort(); }, []);
  useEffect(() => () => { if (videoURL) URL.revokeObjectURL(videoURL); }, [videoURL]);

  const generate = async () => {
    if (!operation || !modelID) return;
    abortRef.current?.abort();
    const controller = new AbortController(); abortRef.current = controller;
    setLoading(true); setJob(undefined); setVideoURL("");
    try {
      const defaults = Object.fromEntries((operation.inputs || []).filter((field) => field.default !== undefined).map((field) => [field.name, field.default]));
      const secondsValue = operation.inputs?.find((field) => field.name === "seconds")?.default ?? effectiveSeconds;
      const created = await invokeOperation(operation, modelID, { prompt, ...defaults, seconds: secondsValue, ...declaredValues(operation, inputValues) }, controller.signal) as unknown;
      if (created instanceof Blob && operation.mode === "sync") {
        setVideoURL(URL.createObjectURL(created));
        return;
      }
      if (operation.mode === "sync") {
        setJob(created as Record<string, unknown>);
        return;
      }
      // The task ID must become cancellable before entering a potentially
      // long first poll. Flush this one boundary synchronously so React cannot
      // batch it until the async handler finishes.
      const asyncJob = created as Record<string, unknown>;
      flushSync(() => setJob(asyncJob));
      const taskID = String(asyncJob[operation.async?.id_field || "id"] || "");
      if (!taskID) throw new Error(t("video.missingID"));
      await poll(operation, modelID, taskID, controller.signal, setJob);
      const content = await retrieveAsync(operation, modelID, taskID, "content", controller.signal) as Blob;
      setVideoURL(URL.createObjectURL(content));
    } catch (error) { if ((error as Error).name !== "AbortError") message.error((error as Error).message); }
    finally { setLoading(false); }
  };
  const cancel = async () => {
    abortRef.current?.abort();
    const taskID = String(job?.[operation?.async?.id_field || "id"] || "");
    if (operation && modelID && taskID) {
      try { setJob(await retrieveAsync(operation, modelID, taskID, "cancel") as Record<string, unknown>); }
      catch (error) { message.error((error as Error).message); }
    }
    setLoading(false);
  };
  // A declared required input (such as the reference image a Ref2VA model needs)
  // must be filled before the request can be sent.
  const missingRequired = (operation?.inputs || []).some((field) => field.required && field.default === undefined && (inputValues[field.name] === undefined || inputValues[field.name] === ""));
  const status = String(job?.[operation?.async?.status_field || "status"] || "");
  const progress = Number(job?.progress || 0);
  const percent = Number.isFinite(progress) ? Math.max(0, Math.min(100, progress)) : 0;
  const requestPreview = operation ? (() => {
    const values = { ...declaredValues(operation, { seconds: operation.inputs?.find((field) => field.name === "seconds")?.default ?? effectiveSeconds }), ...declaredValues(operation, inputValues) };
    for (const field of operation.inputs || []) {
      if (field.required && values[field.name] === undefined) {
        values[field.name] = field.kind === "image" ? "data:image/png;base64,AA==" : "data:application/octet-stream;base64,AA==";
      }
    }
    return composeRequest(operation, modelID, { prompt }, values);
  })() : {};
  if (requested && !operation) return <UnsupportedModel modelID={requested} models={catalog.models} />;
  return (
    <div className="playground-operation-page">
      <div className="playground-operation-toolbar flex flex-wrap items-center gap-2">
        <RequestDrawer
          operation={operation}
          model={modelID}
          body={requestPreview}
          onSend={(raw) => {
            void invokeOperation(operation!, modelID, JSON.parse(raw)).then((value) => {
              if (value instanceof Blob) setVideoURL(URL.createObjectURL(value));
              else setJob(value as Record<string, unknown>);
            });
          }}
        />
        <div className="playground-model-select">
          <OptionSelect
            aria-label={t("video.modelPlaceholder")}
            value={modelID || undefined}
            placeholder={t("video.modelPlaceholder")}
            options={models.map((model) => ({ value: model.id, label: model.label }))}
            onChange={(value) => {
              const next = new URLSearchParams(search);
              next.set("model", value);
              setSearch(next, { replace: true });
            }}
          />
        </div>
        <NumberInput
          aria-label={t("video.seconds")}
          className="w-36"
          min={1}
          max={60}
          ref={secondsInput}
          value={incomplete ? null : seconds}
          onChange={(value) => {
            const partial = value === null && !!secondsInput.current?.validity.badInput;
            setIncomplete(partial);
            if (!partial) setSeconds(value);
          }}
          onBlur={() => {
            setIncomplete(false);
            setSeconds((current) => (current == null || current < 1 ? 4 : Math.min(60, current)));
          }}
          unit={t("video.seconds")}
        />
      </div>
      {!models.length ? (
        <EmptyState description={t("video.noModels")} />
      ) : (
        <div className="playground-operation-grid">
          <section>
            <h5 className="m-0 text-body font-medium text-fg-default"><label htmlFor="playground-video-prompt">{t("video.prompt")}</label></h5>
            <AutoTextarea id="playground-video-prompt" value={prompt} onChange={(event) => setPrompt(event.target.value)} minRows={6} />
            {operation && (
              <InputsForm
                fields={(operation.inputs || []).filter((field) => field.name !== "seconds")}
                values={{ ...Object.fromEntries((operation.inputs || []).filter((field) => field.default !== undefined).map((field) => [field.name, field.default])), ...declaredValues(operation, inputValues) }}
                onChange={(name, value) => setInputValues((current) => ({ ...current, [name]: value }))}
              />
            )}
            <div className="flex flex-wrap items-center gap-2">
              <Button type="button" variant="primary" loading={loading} disabled={!prompt.trim() || missingRequired} onClick={() => void generate()}>
                {t("video.generate")}
              </Button>
              {loading && (
                <Button type="button" variant="destructive" onClick={() => void cancel()}>
                  {t("video.cancel")}
                </Button>
              )}
            </div>
          </section>
          <section>
            <div className="flex flex-wrap items-center gap-2">
              <h5 className="m-0 text-body font-medium text-fg-default">{t("video.result")}</h5>
              {status && <Badge color="gray" size="sm">{status}</Badge>}
            </div>
            {loading && (
              <div className="flex items-center gap-2">
                <Progress value={percent} label={t("video.result")} />
                <span className="text-body tabular-nums">{percent}%</span>
              </div>
            )}
            {videoURL
              ? <video className="playground-generated-video" src={videoURL} controls />
              : job
                ? <pre>{JSON.stringify(job, null, 2)}</pre>
                : <EmptyState compact description={t("video.empty")} />}
          </section>
        </div>
      )}
    </div>
  );
}

async function poll(operation: NonNullable<ReturnType<typeof operationOf>>, model: string, taskID: string, signal: AbortSignal, update: (job: Record<string, unknown>) => void): Promise<void> {
  const lifecycle = operation.async;
  if (!lifecycle) throw new Error("Missing async lifecycle");
  while (!signal.aborted) {
    const job = await retrieveAsync(operation, model, taskID, "poll", signal) as Record<string, unknown>;
    update(job);
    const status = String(job[lifecycle.status_field] || "");
    if (lifecycle.success_statuses.includes(status)) return;
    if (lifecycle.failure_statuses.includes(status)) throw new Error(`Video generation ended with status ${status}`);
    await new Promise<void>((resolve, reject) => { const timer = window.setTimeout(resolve, 1000); signal.addEventListener("abort", () => { window.clearTimeout(timer); reject(new DOMException("Aborted", "AbortError")); }, { once: true }); });
  }
}
