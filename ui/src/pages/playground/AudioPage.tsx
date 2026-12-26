import Mic01Icon from "@hugeicons/core-free-icons/Mic01Icon";
import PauseIcon from "@hugeicons/core-free-icons/PauseIcon";
import PlayCircleIcon from "@hugeicons/core-free-icons/PlayCircleIcon";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import CopyButton from "../../components/CopyButton";
import EmptyState from "../../components/EmptyState";
import { Button } from "../../components/ui/button";
import { formatBytes } from "../../format";
import { createHugeIcon } from "../../lib/huge-icon";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Segmented } from "../../ui-kit/Segmented";
import { Spinner } from "../../ui-kit/Spinner";
import { invokeJSON, invokeMultipart } from "./api";
import { composeRequest, declaredValues } from "./compose";
import { useExampleInput } from "./exampleInput";
import InputsForm from "./InputsForm";
import { modelsForOperation, operationOf } from "./operations";
import RequestDrawer from "./RequestDrawer";
import SleepNotice from "./SleepNotice";
import type { PlaygroundCatalog } from "./types";
import UnsupportedModel from "./UnsupportedModel";
import { useDiscovery } from "./useDiscovery";

const MicIcon = createHugeIcon(Mic01Icon);
const PauseButtonIcon = createHugeIcon(PauseIcon);
const PlayCircleButtonIcon = createHugeIcon(PlayCircleIcon);

export default function AudioPage({ catalog }: { catalog: PlaygroundCatalog }) {
  const { t } = useTranslation("playground");
  const [searchParams, setSearchParams] = useSearchParams();
  const mode = searchParams.get("operation") === "openai.audio.speech" ? "speech" : "transcribe";
  const setMode = (value: "transcribe" | "speech") => {
    const next = new URLSearchParams(searchParams);
    next.set("operation", value === "speech" ? "openai.audio.speech" : "openai.audio.transcribe");
    setSearchParams(next, { replace: true });
  };
  const operationType = mode === "speech" ? "openai.audio.speech" as const : "openai.audio.transcribe" as const;
  const models = modelsForOperation(catalog.models, operationType);
  const requested = searchParams.get("model") || "";
  const model = requested || models[0]?.id || "";
  const operation = operationOf(models.find((item) => item.id === model), operationType);
  const [file, setFile] = useState<File>();
  const voices = useDiscovery<{ voices?: string[] }>(models.find((item) => item.id === model), operation?.discovery?.find((route) => route.name === "voices"));
  const declaredInputs = (operation?.inputs || []).map((field) => field.name === "voice" && voices.data?.voices?.length ? { ...field, options: voices.data.voices } : field);
  const [recording, setRecording] = useState(false);
  const [requestingMicrophone, setRequestingMicrophone] = useState(false);
  const recordingUnavailable = window.isSecureContext === false
    ? "audio.recordInsecure"
    : typeof navigator.mediaDevices?.getUserMedia !== "function" || typeof MediaRecorder !== "function"
      ? "audio.recordUnsupported" : undefined;
  const [recordedSeconds, setRecordedSeconds] = useState(0);
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<unknown>();
  const [elapsedMS, setElapsedMS] = useState<number>();
  const [speechText, setSpeechText] = useExampleInput(operation?.example_input?.input, "Hello from GPUWorks");
  const [inputValues, setInputValues] = useState<Record<string, unknown>>({});
  const declaredInputValues = operation ? declaredValues(operation, inputValues) : {};
  const [rawRequest, setRawRequest] = useState<string>();
  const [audioURL, setAudioURL] = useState("");
  const mountedRef = useRef(true);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const recorderRef = useRef<MediaRecorder>(undefined);
  const streamRef = useRef<MediaStream>(undefined);
  const timerRef = useRef<number>(undefined);
  const abortRef = useRef<AbortController>(undefined);

  // Discovery is asynchronous.  A CustomVoice operation is unusable until
  // the voice list arrives, so select the first advertised voice as the
  // page's default.  Keep the initial render alive while the discovery
  // request is in flight; composeRequest intentionally rejects incomplete
  // requests, while the request drawer still needs a draft to render.
  useEffect(() => {
    if (!operation?.inputs?.some((field) => field.name === "voice")) return;
    const firstVoice = voices.data?.voices?.[0];
    if (!firstVoice) return;
    setInputValues((current) => current.voice === undefined ? { ...current, voice: firstVoice } : current);
  }, [operation, voices.data]);

  useEffect(() => {
    const next = new URLSearchParams(searchParams);
    next.set("operation", operationType);
    if (model) next.set("model", model); else next.delete("model");
    if (next.toString() !== searchParams.toString()) setSearchParams(next, { replace: true });
  }, [model, operationType, searchParams, setSearchParams]);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      const recorder = recorderRef.current;
      if (recorder) {
        recorder.onstop = null;
        recorder.ondataavailable = null;
        if (recorder.state !== "inactive") recorder.stop();
      }
      streamRef.current?.getTracks().forEach((track) => track.stop());
      if (timerRef.current) window.clearInterval(timerRef.current);
      abortRef.current?.abort();
    };
  }, []);
  useEffect(() => () => { if (audioURL) URL.revokeObjectURL(audioURL); }, [audioURL]);

  const chooseAudio = (next: File) => {
    setFile(next);
    setResult(undefined);
    setElapsedMS(undefined);
  };
  const selectModel = (value: string) => {
    const next = new URLSearchParams(searchParams);
    next.set("model", value);
    setSearchParams(next, { replace: true });
  };
  const startRecording = async () => {
    if (recordingUnavailable || requestingMicrophone) return;
    setRequestingMicrophone(true);
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      if (!mountedRef.current) {
        stream.getTracks().forEach((track) => track.stop());
        return;
      }
      streamRef.current = stream;
      const chunks: Blob[] = [];
      const recorder = new MediaRecorder(stream);
      recorder.ondataavailable = (event) => { if (event.data.size) chunks.push(event.data); };
      recorder.onstop = () => {
        const mime = recorder.mimeType || "audio/webm";
        setFile(new File(chunks, `recording-${Date.now()}.webm`, { type: mime }));
        setResult(undefined);
        setElapsedMS(undefined);
        stream.getTracks().forEach((track) => track.stop());
        streamRef.current = undefined;
        recorderRef.current = undefined;
      };
      recorderRef.current = recorder;
      setRecordedSeconds(0);
      setRecording(true);
      recorder.start(250);
      timerRef.current = window.setInterval(() => setRecordedSeconds((value) => value + 1), 1000);
    } catch (error) {
      const recorder = recorderRef.current;
      if (recorder) {
        recorder.onstop = null;
        recorder.ondataavailable = null;
        if (recorder.state !== "inactive") recorder.stop();
      }
      streamRef.current?.getTracks().forEach((track) => track.stop());
      streamRef.current = undefined;
      recorderRef.current = undefined;
      if (timerRef.current) window.clearInterval(timerRef.current);
      if (mountedRef.current) {
        setRecording(false);
        message.error(t("audio.recordFailed", { detail: (error as Error).message }));
      }
    } finally {
      if (mountedRef.current) setRequestingMicrophone(false);
    }
  };
  const stopRecording = () => {
    recorderRef.current?.stop();
    if (timerRef.current) window.clearInterval(timerRef.current);
    setRecording(false);
  };
  const submit = async (rawOverride?: string) => {
    if (!operation || !model || (mode === "transcribe" && !file) || (mode === "speech" && !speechText.trim())) return;
    const controller = new AbortController();
    abortRef.current = controller;
    setLoading(true);
    setResult(undefined);
    setElapsedMS(undefined);
    const started = performance.now();
    try {
      const value = mode === "transcribe"
        ? await invokeMultipart(operation, model, {}, file, controller.signal)
        : await invokeJSON(operation, model, rawOverride || rawRequest ? JSON.parse(rawOverride || rawRequest!) : composeRequest(operation, model, { input: speechText }, declaredInputValues), controller.signal);
      // Blob can come from a different realm (for example, the fetch
      // implementation in a test runner or an embedded webview).  An
      // instanceof check would reject an otherwise valid binary response.
      if (isBlobLike(value)) {
        if (audioURL) URL.revokeObjectURL(audioURL);
        setAudioURL(URL.createObjectURL(value));
        setResult({ audio: true, bytes: value.size });
      } else {
        setResult(value);
      }
      setElapsedMS(performance.now() - started);
    } catch (error) {
      if ((error as Error).name !== "AbortError") message.error((error as Error).message);
    } finally {
      setLoading(false);
      abortRef.current = undefined;
    }
  };
  const text = typeof result === "object" && result && "text" in result ? String((result as { text: unknown }).text) : result && !audioURL ? JSON.stringify(result, null, 2) : "";

  return (
    <div className="playground-audio-page">
      <section className="playground-audio-workbench">
        <div className="playground-audio-toolbar">
          <Segmented
            label={t("page.audio")}
            value={mode}
            options={[{ value: "transcribe", label: t("audio.transcribe") }, { value: "speech", label: t("audio.speech") }]}
            onChange={(value) => { setMode(value as "transcribe" | "speech"); setResult(undefined); setAudioURL(""); }}
          />
          <div className="playground-model-select">
            <OptionSelect
              key={operation ? "available" : "unavailable"}
              aria-label={t("audio.modelPlaceholder")}
              onKeyDownCapture={(event) => {
                if (event.key.length !== 1 || event.key === " " || event.altKey || event.ctrlKey || event.metaKey || event.nativeEvent.isComposing) return;
                event.stopPropagation();
                event.preventDefault();
                if (event.currentTarget.getAttribute("aria-expanded") !== "true") event.currentTarget.click();
              }}
              value={model || undefined}
              placeholder={t("audio.modelPlaceholder")}
              onChange={selectModel}
              options={models.map((item) => ({ value: item.id, label: item.label }))}
            />
          </div>
          {mode === "speech" && <RequestDrawer operation={operation} model={model} body={composeDraft(operation || { type: operationType, endpoint: "/v1/audio/speech", mode: "sync", request_encodings: ["json"], renderer: "audio", response: "audio" }, model, { input: speechText }, declaredInputValues)} onSend={(raw) => { setRawRequest(raw); void submit(raw); }} />}
          {model && <SleepNotice model={catalog.models.find((item) => item.id === model)} />}
        </div>
        {requested && !operation ? <UnsupportedModel modelID={requested} models={catalog.models} /> : !models.length ? (
          <EmptyState description={t("audio.noModels")} />
        ) : (
          mode === "speech" ? (
            <div className="playground-audio-input">
              <h5 className="m-0 text-fg-default font-medium">{t("audio.speechInput")}</h5>
              <AutoTextarea
                aria-label={t("audio.speechInput")}
                value={speechText}
                onChange={(event) => setSpeechText(event.target.value)}
                minRows={5}
              />
              {declaredInputs.length > 0 && <InputsForm fields={declaredInputs} values={inputValues} onChange={(name, value) => setInputValues((current) => ({ ...current, [name]: value }))} />}
              <Button type="button" variant="primary" size="lg" disabled={!speechText.trim() || !model} loading={loading} onClick={() => void submit()}>
                {t("audio.synthesize")}
              </Button>
              {loading && (
                <div className="playground-transcribing">
                  <Spinner label="" />
                  <Button type="button" variant="secondary" size="sm" onClick={() => abortRef.current?.abort()}>{t("audio.stop")}</Button>
                </div>
              )}
            </div>
          ) : (
            <div className="playground-audio-input">
              <div className={`playground-recorder${recording ? " is-recording" : ""}`}>
                <div className="playground-recorder-icon"><MicIcon size={26} aria-hidden="true" /></div>
                <h5 className="m-0 text-fg-default font-medium" style={{ overflowWrap: "anywhere" }}>{recording ? formatDuration(recordedSeconds) : file?.name || t("audio.input")}</h5>
                <span className="text-label text-fg-muted">{file ? formatFileSize(file.size) : t("audio.formats")}</span>
                <div className="flex flex-wrap items-center justify-center gap-2">
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept="audio/*"
                    className="sr-only"
                    tabIndex={-1}
                    onChange={(event) => {
                      const next = event.target.files?.[0];
                      if (next) chooseAudio(next);
                      event.target.value = "";
                    }}
                  />
                  <Button type="button" variant="secondary" leadingIcon={ConsoleIcon.upload}
                    onClick={() => fileInputRef.current?.click()}
                    onDragOver={(event) => event.preventDefault()}
                    onDrop={(event) => {
                      event.preventDefault();
                      const next = Array.from(event.dataTransfer.files).find((item) => item.type.startsWith("audio/"));
                      if (next) chooseAudio(next);
                    }}
                  >
                    {t("audio.select")}
                  </Button>
                  {recording ? (
                    <Button type="button" variant="destructive" leadingIcon={PauseButtonIcon} onClick={stopRecording}>{t("audio.stopRecording")}</Button>
                  ) : (
                    <Button type="button" variant="secondary" leadingIcon={PlayCircleButtonIcon} disabled={Boolean(recordingUnavailable)} loading={requestingMicrophone} onClick={startRecording}>{t("audio.startRecording")}</Button>
                  )}
                  {file && (
                    <Button type="button" variant="ghost" className="text-fg-danger hover:text-fg-danger" leadingIcon={ConsoleIcon.delete} onClick={() => { setFile(undefined); setResult(undefined); setElapsedMS(undefined); }}>
                      {t("audio.remove")}
                    </Button>
                  )}
                </div>
              </div>
              {recordingUnavailable && <Notice tone="warning" title={t(recordingUnavailable)} />}
              <Button type="button" variant="primary" size="lg" disabled={!file || !model} loading={loading} onClick={() => void submit()}>
                {t("audio.start")}
              </Button>
              {loading && (
                <div className="playground-transcribing">
                  <Spinner label={t("audio.transcribing")} />
                  <Button type="button" variant="secondary" size="sm" onClick={() => abortRef.current?.abort()}>{t("audio.stop")}</Button>
                </div>
              )}
            </div>
          )
        )}
      </section>
      <section className="playground-transcript">
        <div className="playground-transcript-header">
          <h5 className="m-0 text-fg-default font-medium">{t("audio.result")}</h5>
          {elapsedMS !== undefined && <span className="text-label text-fg-muted">{t("audio.elapsed", { seconds: (elapsedMS / 1000).toFixed(2) })}</span>}
        </div>
        {audioURL ? (
          <audio src={audioURL} controls />
        ) : text ? (
          <div className="playground-transcript-text flex items-start justify-between gap-2">
            <p className="m-0 min-w-0 flex-1" style={{ overflowWrap: "anywhere" }}>{text}</p>
            <CopyButton size="small" text={text} label={t("common:copy.named", { name: t("audio.result") })} />
          </div>
        ) : (
          <div className="mt-24">
            <EmptyState compact description={t("audio.empty")} />
          </div>
        )}
      </section>
    </div>
  );
}

function isBlobLike(value: unknown): value is Blob {
  return !!value && typeof value === "object" && typeof (value as Blob).size === "number" && typeof (value as Blob).arrayBuffer === "function";
}

function composeDraft(operation: Parameters<typeof composeRequest>[0], model: string, primary: Record<string, unknown>, values: Record<string, unknown>): Record<string, unknown> {
  try {
    return composeRequest(operation, model, primary, values);
  } catch {
    const body: Record<string, unknown> = { ...primary, ...(operation.request_defaults || {}) };
    for (const field of operation.inputs || []) if (field.default !== undefined && body[field.name] === undefined) body[field.name] = field.default;
    Object.assign(body, values);
    body.model = model;
    return body;
  }
}

function formatDuration(seconds: number): string {
  return `${String(Math.floor(seconds / 60)).padStart(2, "0")}:${String(seconds % 60).padStart(2, "0")}`;
}

const formatFileSize = (bytes: number) => formatBytes(bytes, { minUnit: "KiB", maxUnit: "MiB" });
