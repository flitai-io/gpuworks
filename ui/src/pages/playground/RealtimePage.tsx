import CameraVideoIcon from "@hugeicons/core-free-icons/CameraVideoIcon";
import Eraser01Icon from "@hugeicons/core-free-icons/Eraser01Icon";
import Mic01Icon from "@hugeicons/core-free-icons/Mic01Icon";
import PauseIcon from "@hugeicons/core-free-icons/PauseIcon";
import SentIcon from "@hugeicons/core-free-icons/SentIcon";
import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import EmptyState from "../../components/EmptyState";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { createHugeIcon } from "../../lib/huge-icon";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Segmented } from "../../ui-kit/Segmented";
import { modelsForOperation, operationOf } from "./operations";
import {
  chunkPcm16Base64,
  decodeWavToPcm16,
  REALTIME_SAMPLE_RATE,
  RealtimeAudioPlayer,
  RealtimeMicCapture,
} from "./realtimeAudio";
import RequestDrawer from "./RequestDrawer";
import SleepNotice from "./SleepNotice";
import type { PlaygroundCatalog, PlaygroundModel } from "./types";
import UnsupportedModel from "./UnsupportedModel";

const MicIcon = createHugeIcon(Mic01Icon);
const PauseButtonIcon = createHugeIcon(PauseIcon);
const CameraIcon = createHugeIcon(CameraVideoIcon);
const SendIcon = createHugeIcon(SentIcon);
const ClearIcon = createHugeIcon(Eraser01Icon);

type ConnectionState = "disconnected" | "connecting" | "connected";
type RealtimeView = "voice" | "protocol";
type InteractionMode = "duplex" | "turn";

interface TranscriptEntry {
  id: number;
  kind: "assistant" | "user" | "system";
  text: string;
}

interface TurnMetrics {
  firstTextMS?: number;
  firstAudioMS?: number;
  audioSec: number;
}

function modelSupportsCamera(selected?: PlaygroundModel): boolean {
  const mods = [...(selected?.input_modalities || []), ...(selected?.modalities || [])];
  return mods.some((item) => item === "video" || item === "image");
}

function isAudioDeltaEvent(type: string): boolean {
  return type === "response.audio.delta" || type === "response.output_audio.delta";
}

function isTextDeltaEvent(type: string): boolean {
  return type === "response.text.delta"
    || type === "response.audio_transcript.delta"
    || type === "response.output_audio_transcript.delta";
}

const MAX_EVENT_LOG_LINES = 200;

function formatEventLogLine(raw: string): string {
  if (raw.length <= 240) return raw;
  try {
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    const type = typeof parsed.type === "string" ? parsed.type : "";
    let changed = false;
    if (isAudioDeltaEvent(type) && typeof parsed.delta === "string" && parsed.delta.length > 200) {
      parsed.delta = `[audio ${parsed.delta.length} base64 chars]`;
      changed = true;
    }
    if (typeof parsed.audio === "string" && parsed.audio.length > 200) {
      parsed.audio = `[audio ${parsed.audio.length} base64 chars]`;
      changed = true;
    }
    if (typeof parsed.image === "string" && parsed.image.length > 200) {
      parsed.image = `[image ${parsed.image.length} base64 chars]`;
      changed = true;
    }
    return changed ? JSON.stringify(parsed) : raw;
  } catch {
    return raw;
  }
}

function appendEventLog(current: string[], entry: string): string[] {
  const next = [...current, formatEventLogLine(entry)];
  return next.length > MAX_EVENT_LOG_LINES ? next.slice(next.length - MAX_EVENT_LOG_LINES) : next;
}

export default function RealtimePage({ catalog }: { catalog: PlaygroundCatalog }) {
  const { t } = useTranslation("playground");
  const [searchParams, setSearchParams] = useSearchParams();
  const models = modelsForOperation(catalog.models, "openai.realtime");
  const requested = searchParams.get("model") || "";
  const model = requested || models[0]?.id || "";
  const selectedModel = models.find((item) => item.id === model);
  const operation = operationOf(selectedModel, "openai.realtime");
  const supportsCamera = modelSupportsCamera(selectedModel);

  const [view, setView] = useState<RealtimeView>("voice");
  const [mode, setMode] = useState<InteractionMode>("duplex");
  const [state, setState] = useState<ConnectionState>("disconnected");
  const [sessionReady, setSessionReady] = useState(false);
  const [micActive, setMicActive] = useState(false);
  const [requestingMic, setRequestingMic] = useState(false);
  const [cameraActive, setCameraActive] = useState(false);
  const [aiSpeaking, setAiSpeaking] = useState(false);
  const [micLevel, setMicLevel] = useState(0);
  const [instructions, setInstructions] = useState("");
  const [transcript, setTranscript] = useState<TranscriptEntry[]>([]);
  const [metrics, setMetrics] = useState<TurnMetrics>({ audioSec: 0 });
  const [uploadingWav, setUploadingWav] = useState(false);

  const defaultEvent = JSON.stringify({ type: "session.update", model, session: {} });
  const [event, setEvent] = useState(defaultEvent);
  const [events, setEvents] = useState<string[]>([]);

  const socketRef = useRef<WebSocket>(undefined);
  const micRef = useRef<RealtimeMicCapture>(undefined);
  const playerRef = useRef<RealtimeAudioPlayer>(undefined);
  const camStreamRef = useRef<MediaStream>(undefined);
  const camTimerRef = useRef<number>(undefined);
  const videoRef = useRef<HTMLVideoElement>(null);
  const wavInputRef = useRef<HTMLInputElement>(null);
  const transcriptEndRef = useRef<HTMLDivElement>(null);

  const viewRef = useRef<RealtimeView>(view);
  const modeRef = useRef<InteractionMode>(mode);
  const instructionsRef = useRef(instructions);
  const turnStartRef = useRef(0);
  const firstTextRef = useRef<number | undefined>(undefined);
  const firstAudioRef = useRef<number | undefined>(undefined);
  const audioSecRef = useRef(0);
  const activeAssistantIDRef = useRef<number | undefined>(undefined);
  const nextEntryIDRef = useRef(1);
  const loudFramesRef = useRef(0);
  const pendingActionRef = useRef<(() => void) | undefined>(undefined);

  viewRef.current = view;
  modeRef.current = mode;
  instructionsRef.current = instructions;

  const micUnavailable = window.isSecureContext === false
    ? "realtime.micInsecure"
    : typeof navigator.mediaDevices?.getUserMedia !== "function"
      ? "realtime.micUnsupported" : undefined;

  const appendTranscript = useCallback((kind: TranscriptEntry["kind"], text: string) => {
    const id = nextEntryIDRef.current++;
    setTranscript((current) => [...current, { id, kind, text }]);
    return id;
  }, []);

  const appendAssistantDelta = useCallback((delta: string) => {
    if (!delta) return;
    if (activeAssistantIDRef.current === undefined) {
      const id = nextEntryIDRef.current++;
      activeAssistantIDRef.current = id;
      setTranscript((current) => [...current, { id, kind: "assistant", text: delta }]);
      return;
    }
    const targetID = activeAssistantIDRef.current;
    setTranscript((current) => current.map((item) => item.id === targetID ? { ...item, text: item.text + delta } : item));
  }, []);

  const sendJSON = useCallback((payload: Record<string, unknown>, recordLog = false) => {
    const socket = socketRef.current;
    if (socket?.readyState !== WebSocket.OPEN) return false;
    const raw = JSON.stringify(payload);
    socket.send(raw);
    if (recordLog) setEvents((current) => [...current, `> ${raw}`]);
    return true;
  }, []);

  const stopCamera = useCallback(() => {
    if (camTimerRef.current !== undefined) {
      window.clearInterval(camTimerRef.current);
      camTimerRef.current = undefined;
    }
    camStreamRef.current?.getTracks().forEach((track) => track.stop());
    camStreamRef.current = undefined;
    if (videoRef.current) videoRef.current.srcObject = null;
    setCameraActive(false);
  }, []);

  const stopMic = useCallback(() => {
    micRef.current?.stop();
    micRef.current = undefined;
    setMicActive(false);
    setMicLevel(0);
    loudFramesRef.current = 0;
  }, []);

  const interruptPlayback = useCallback((notifyServer: boolean) => {
    playerRef.current?.interrupt();
    setAiSpeaking(false);
    if (notifyServer && sendJSON({ type: "response.cancel" })) {
      appendTranscript("system", t("realtime.interrupted"));
    }
  }, [appendTranscript, sendJSON, t]);

  const stopAllMedia = useCallback(() => {
    pendingActionRef.current = undefined;
    stopMic();
    stopCamera();
    playerRef.current?.interrupt();
    setAiSpeaking(false);
    setSessionReady(false);
    activeAssistantIDRef.current = undefined;
    turnStartRef.current = 0;
  }, [stopCamera, stopMic]);

  const sendSessionUpdate = useCallback(() => {
    const session: Record<string, unknown> = {
      modalities: ["text", "audio"],
      input_sample_rate: REALTIME_SAMPLE_RATE,
    };
    const trimmed = instructionsRef.current.trim();
    if (trimmed) session.instructions = trimmed;
    sendJSON({ type: "session.update", session });
  }, [sendJSON]);

  const handleServerEvent = useCallback((raw: string) => {
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(raw) as Record<string, unknown>;
    } catch {
      return;
    }
    const type = typeof parsed.type === "string" ? parsed.type : "";
    if (!type) return;

    if (type === "session.created") {
      if (viewRef.current === "voice") sendSessionUpdate();
      return;
    }
    if (type === "session.updated") {
      setSessionReady(true);
      const pending = pendingActionRef.current;
      pendingActionRef.current = undefined;
      pending?.();
      return;
    }
    if (type === "response.created") {
      activeAssistantIDRef.current = undefined;
      firstTextRef.current = undefined;
      firstAudioRef.current = undefined;
      audioSecRef.current = 0;
      if (!turnStartRef.current) turnStartRef.current = performance.now();
      setMetrics({ audioSec: 0 });
      return;
    }
    if (isTextDeltaEvent(type)) {
      const delta = typeof parsed.delta === "string" ? parsed.delta : "";
      if (firstTextRef.current === undefined && turnStartRef.current) {
        firstTextRef.current = Math.round(performance.now() - turnStartRef.current);
      }
      appendAssistantDelta(delta);
      setMetrics({ firstTextMS: firstTextRef.current, firstAudioMS: firstAudioRef.current, audioSec: audioSecRef.current });
      return;
    }
    if (isAudioDeltaEvent(type)) {
      const delta = typeof parsed.delta === "string" ? parsed.delta : "";
      if (!delta) return;
      if (firstAudioRef.current === undefined && turnStartRef.current) {
        firstAudioRef.current = Math.round(performance.now() - turnStartRef.current);
      }
      if (!playerRef.current) playerRef.current = new RealtimeAudioPlayer(setAiSpeaking);
      audioSecRef.current += playerRef.current.enqueue(delta);
      setMetrics({ firstTextMS: firstTextRef.current, firstAudioMS: firstAudioRef.current, audioSec: audioSecRef.current });
      return;
    }
    if (type === "response.done" || type === "response.cancelled") {
      activeAssistantIDRef.current = undefined;
      turnStartRef.current = 0;
      return;
    }
    if (type === "error") {
      const errObj = parsed.error as { message?: string } | string | undefined;
      const detail = typeof errObj === "string" ? errObj : errObj?.message || JSON.stringify(parsed);
      appendTranscript("system", t("realtime.serverError", { detail }));
    }
  }, [appendAssistantDelta, appendTranscript, sendSessionUpdate, t]);

  useEffect(() => {
    const next = new URLSearchParams(searchParams);
    next.set("operation", "openai.realtime");
    if (model) next.set("model", model); else next.delete("model");
    if (next.toString() !== searchParams.toString()) setSearchParams(next, { replace: true });
  }, [model, searchParams, setSearchParams]);

  useEffect(() => setEvent(defaultEvent), [defaultEvent]);

  useEffect(() => {
    transcriptEndRef.current?.scrollIntoView?.({ block: "end" });
  }, [transcript]);

  useEffect(() => {
    return () => {
      socketRef.current?.close();
      socketRef.current = undefined;
      micRef.current?.stop();
      micRef.current = undefined;
      if (camTimerRef.current !== undefined) window.clearInterval(camTimerRef.current);
      camStreamRef.current?.getTracks().forEach((track) => track.stop());
      playerRef.current?.close();
      playerRef.current = undefined;
    };
  }, []);

  const connect = useCallback((onReady?: () => void) => {
    if (!operation || !model) return;
    if (socketRef.current && socketRef.current.readyState === WebSocket.OPEN) {
      onReady?.();
      return;
    }
    if (socketRef.current) return;
    if (onReady) pendingActionRef.current = onReady;

    const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const url = `${protocol}//${window.location.host}/api/v1/playground${operation.endpoint}?model=${encodeURIComponent(model)}`;
    setState("connecting");
    setSessionReady(false);
    setEvents([]);
    const socket = new WebSocket(url);
    socketRef.current = socket;
    socket.onopen = () => {
      setState("connected");
      setEvents((current) => appendEventLog(current, t("realtime.connected")));
    };
    socket.onmessage = (incoming) => {
      if (typeof incoming.data === "string") {
        setEvents((current) => appendEventLog(current, incoming.data as string));
        handleServerEvent(incoming.data);
      } else {
        setEvents((current) => appendEventLog(current, t("realtime.binaryEvent")));
      }
    };
    socket.onerror = () => {
      setEvents((current) => appendEventLog(current, t("realtime.connectionError")));
    };
    socket.onclose = (closeEvent) => {
      socketRef.current = undefined;
      stopAllMedia();
      setState("disconnected");
      setEvents((current) => appendEventLog(current, t("realtime.disconnected")));
      if (closeEvent?.code === 1013) {
        appendTranscript("system", t("realtime.sessionBusy"));
      } else if (closeEvent?.reason) {
        appendTranscript("system", t("realtime.closedWithReason", { reason: closeEvent.reason }));
      }
    };
  }, [appendTranscript, handleServerEvent, model, operation, stopAllMedia, t]);

  const disconnect = useCallback(() => {
    stopAllMedia();
    socketRef.current?.close();
  }, [stopAllMedia]);

  const beginMicCapture = useCallback(async () => {
    if (micUnavailable) {
      message.error(t(micUnavailable));
      return;
    }
    setRequestingMic(true);
    try {
      if (!playerRef.current) playerRef.current = new RealtimeAudioPlayer(setAiSpeaking);
      await playerRef.current.prepare();
      const capture = new RealtimeMicCapture();
      await capture.start({
        onLevel: (rms) => {
          setMicLevel(Math.min(100, Math.round(rms * 420)));
          if (modeRef.current === "duplex" && playerRef.current?.isPlaying && rms > 0.08) {
            loudFramesRef.current += 1;
            if (loudFramesRef.current >= 3) {
              loudFramesRef.current = 0;
              interruptPlayback(true);
            }
          } else {
            loudFramesRef.current = 0;
          }
          if (rms > 0.02 && !turnStartRef.current) {
            turnStartRef.current = performance.now();
          }
        },
        onChunk: (pcmBase64) => {
          sendJSON({ type: "input_audio_buffer.append", audio: pcmBase64 });
        },
      });
      micRef.current = capture;
      setMicActive(true);
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      message.error(t("realtime.micFailed", { detail }));
    } finally {
      setRequestingMic(false);
    }
  }, [interruptPlayback, micUnavailable, sendJSON, t]);

  const toggleMic = () => {
    if (micActive) {
      stopMic();
      return;
    }
    if (state !== "connected") {
      connect(() => { void beginMicCapture(); });
      return;
    }
    void beginMicCapture();
  };

  const toggleCamera = async () => {
    if (cameraActive) {
      stopCamera();
      return;
    }
    if (micUnavailable) {
      message.error(t(micUnavailable));
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ video: { width: 640, height: 360 } });
      camStreamRef.current = stream;
      setCameraActive(true);
      if (videoRef.current) videoRef.current.srcObject = stream;
      const canvas = document.createElement("canvas");
      canvas.width = 448;
      canvas.height = 252;
      const ctx = canvas.getContext("2d");
      camTimerRef.current = window.setInterval(() => {
        const video = videoRef.current;
        if (!video || !ctx || video.readyState < 2) return;
        ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
        const dataURL = canvas.toDataURL("image/jpeg", 0.72);
        const base64 = dataURL.split(",")[1];
        if (base64) sendJSON({ type: "input_video_frame", image: base64 });
      }, 1000);
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      message.error(t("realtime.cameraFailed", { detail }));
      stopCamera();
    }
  };

  const streamDecodedWav = useCallback((name: string, pcm16: Uint8Array, durationSec: number) => {
    if (!playerRef.current) playerRef.current = new RealtimeAudioPlayer(setAiSpeaking);
    void playerRef.current.prepare();
    const chunks = chunkPcm16Base64(pcm16);
    for (const chunk of chunks) {
      sendJSON({ type: "input_audio_buffer.append", audio: chunk });
    }
    turnStartRef.current = performance.now();
    sendJSON({ type: "input_audio_buffer.commit" });
    sendJSON({ type: "response.create" });
    appendTranscript("user", t("realtime.wavSent", { name, seconds: durationSec.toFixed(1) }));
  }, [appendTranscript, sendJSON, t]);

  const handleWavFile = async (file?: File) => {
    if (!file) return;
    setUploadingWav(true);
    try {
      const buffer = await file.arrayBuffer();
      const decoded = decodeWavToPcm16(buffer, REALTIME_SAMPLE_RATE);
      if (state !== "connected" || !sessionReady) {
        if (state === "connected") {
          sendSessionUpdate();
          streamDecodedWav(file.name, decoded.pcm16, decoded.durationSec);
        } else {
          connect(() => streamDecodedWav(file.name, decoded.pcm16, decoded.durationSec));
        }
      } else {
        streamDecodedWav(file.name, decoded.pcm16, decoded.durationSec);
      }
    } catch (error) {
      const detail = error instanceof Error ? error.message : String(error);
      message.error(t("realtime.wavInvalid", { detail }));
    } finally {
      setUploadingWav(false);
      if (wavInputRef.current) wavInputRef.current.value = "";
    }
  };

  const commitTurn = () => {
    if (state !== "connected") return;
    turnStartRef.current = performance.now();
    sendJSON({ type: "input_audio_buffer.commit" });
    sendJSON({ type: "response.create" });
  };

  const sendRawEvent = () => {
    if (socketRef.current?.readyState !== WebSocket.OPEN) return;
    try {
      const normalized = JSON.stringify(JSON.parse(event));
      socketRef.current.send(normalized);
      setEvents((current) => [...current, `> ${normalized}`]);
    } catch (error) {
      message.error(t("realtime.invalidJSON", { detail: (error as Error).message }));
    }
  };

  if (requested && !operation) return <UnsupportedModel modelID={requested} models={catalog.models} />;
  if (!models.length) return <EmptyState description={t("realtime.noModels")} />;

  return (
    <div className="playground-operation-page">
      <div className="playground-operation-toolbar flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <RequestDrawer
            operation={operation}
            model={model}
            body={{ type: "session.update", model, session: {} }}
            onSend={(raw) => { setEvent(raw); if (socketRef.current?.readyState === WebSocket.OPEN) socketRef.current.send(raw); }}
          />
          <div className="playground-model-select">
            <OptionSelect
              aria-label={t("realtime.modelPlaceholder")}
              value={model || undefined}
              placeholder={t("realtime.modelPlaceholder")}
              options={models.map((item) => ({ value: item.id, label: item.label }))}
              onChange={(value) => {
                disconnect();
                const next = new URLSearchParams(searchParams);
                next.set("model", value);
                setSearchParams(next, { replace: true });
              }}
            />
          </div>
          <Badge status={state === "connected" ? "success" : state === "connecting" ? "info" : "neutral"}>
            {t(`realtime.${state}`)}
          </Badge>
          {state === "disconnected"
            ? <Button type="button" variant="primary" onClick={() => connect()}>{t("realtime.connect")}</Button>
            : <Button type="button" variant="destructive" onClick={disconnect}>{t("realtime.disconnect")}</Button>}
        </div>
        <Segmented
          label={t("realtime.viewLabel")}
          value={view}
          onChange={(value) => setView(value as RealtimeView)}
          options={[
            { value: "voice", label: t("realtime.voiceView") },
            { value: "protocol", label: t("realtime.protocolView") },
          ]}
        />
      </div>

      <SleepNotice model={selectedModel} />

      {view === "voice" ? (
        <div className="playground-operation-grid">
          <section>
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-body font-medium text-fg-default">{t("realtime.interactionMode")}</span>
              <Segmented
                label={t("realtime.interactionMode")}
                value={mode}
                onChange={(value) => setMode(value as InteractionMode)}
                options={[
                  { value: "duplex", label: t("realtime.duplexMode") },
                  { value: "turn", label: t("realtime.turnMode") },
                ]}
              />
            </div>

            {micUnavailable && <Notice tone="warning" title={t(micUnavailable)} />}

            <div className={`playground-realtime-stage${micActive ? " is-live" : ""}`}>
              <div className="flex flex-wrap items-center justify-center gap-2">
                <Button
                  type="button"
                  variant={micActive ? "destructive" : "primary"}
                  leadingIcon={micActive ? PauseButtonIcon : MicIcon}
                  loading={requestingMic}
                  disabled={!!micUnavailable && !micActive}
                  onClick={toggleMic}
                >
                  {micActive ? t("realtime.stopMic") : t("realtime.startMic")}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  leadingIcon={ConsoleIcon.upload}
                  loading={uploadingWav}
                  onClick={() => wavInputRef.current?.click()}
                >
                  {t("realtime.uploadWav")}
                </Button>
                <input
                  ref={wavInputRef}
                  type="file"
                  accept=".wav,audio/wav"
                  aria-label={t("realtime.uploadWav")}
                  className="playground-hidden-input"
                  onChange={(change) => { void handleWavFile(change.target.files?.[0]); }}
                />
                {supportsCamera && (
                  <Button
                    type="button"
                    variant={cameraActive ? "destructive" : "secondary"}
                    leadingIcon={CameraIcon}
                    disabled={!!micUnavailable && !cameraActive}
                    onClick={() => { void toggleCamera(); }}
                  >
                    {cameraActive ? t("realtime.stopCamera") : t("realtime.startCamera")}
                  </Button>
                )}
              </div>

              <div className="flex flex-wrap items-center justify-center gap-2">
                <Button
                  type="button"
                  variant="secondary"
                  leadingIcon={SendIcon}
                  disabled={state !== "connected"}
                  onClick={commitTurn}
                >
                  {t("realtime.sendReply")}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  disabled={state !== "connected" && !aiSpeaking}
                  onClick={() => interruptPlayback(true)}
                >
                  {t("realtime.interrupt")}
                </Button>
              </div>

              <div className="playground-realtime-meter-row">
                <span className="text-xs text-fg-muted">
                  {aiSpeaking ? t("realtime.speaking") : micActive ? t("realtime.listening") : t("realtime.idle")}
                </span>
                <div className="playground-realtime-meter" role="meter" aria-label={t("realtime.micLevel")} aria-valuemin={0} aria-valuemax={100} aria-valuenow={micLevel}>
                  <div className="playground-realtime-meter-fill" style={{ width: `${micLevel}%` }} />
                </div>
              </div>

              <div className="playground-realtime-metrics">
                <span>{t("realtime.firstText", { ms: metrics.firstTextMS ?? "--" })}</span>
                <span>{t("realtime.firstAudio", { ms: metrics.firstAudioMS ?? "--" })}</span>
                <span>{t("realtime.audioDuration", { seconds: metrics.audioSec.toFixed(2) })}</span>
              </div>

              {supportsCamera && (
                <video
                  ref={videoRef}
                  autoPlay
                  muted
                  playsInline
                  className={`playground-realtime-camera${cameraActive ? " is-active" : ""}`}
                />
              )}
            </div>

            <div className="playground-field">
              <div className="flex items-center justify-between gap-2">
                <label className="text-body font-medium text-fg-default" htmlFor="realtime-instructions">
                  {t("realtime.instructions")}
                </label>
                {state === "connected" && (
                  <Button type="button" variant="secondary" size="sm" onClick={sendSessionUpdate}>
                    {t("realtime.applyInstructions")}
                  </Button>
                )}
              </div>
              <AutoTextarea
                id="realtime-instructions"
                aria-label={t("realtime.instructions")}
                placeholder={t("realtime.instructionsPlaceholder")}
                value={instructions}
                onChange={(change) => setInstructions(change.target.value)}
                minRows={2}
              />
            </div>
          </section>

          <section>
            <div className="flex items-center justify-between gap-2">
              <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.transcript")}</h5>
              <Button
                type="button"
                variant="secondary"
                size="sm"
                leadingIcon={ClearIcon}
                disabled={!transcript.length}
                onClick={() => setTranscript([])}
              >
                {t("realtime.clear")}
              </Button>
            </div>
            <div className="playground-realtime-transcript">
              {transcript.length === 0 ? (
                <p className="m-0 text-sm text-fg-muted">{t("realtime.transcriptEmpty")}</p>
              ) : (
                transcript.map((item) => (
                  <div key={item.id} className={`playground-realtime-entry is-${item.kind}`}>
                    <span className="playground-realtime-role">{t(`realtime.role.${item.kind}`)}</span>
                    <div className="playground-realtime-text">{item.text}</div>
                  </div>
                ))
              )}
              <div ref={transcriptEndRef} />
            </div>
          </section>
        </div>
      ) : (
        <div className="playground-realtime-page">
          <div className="flex w-full flex-col gap-4">
            <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.outgoingEvent")}</h5>
            <AutoTextarea aria-label={t("realtime.outgoingEvent")} value={event} onChange={(change) => setEvent(change.target.value)} minRows={4} />
            <Button type="button" variant="secondary" className="self-start" disabled={state !== "connected"} onClick={sendRawEvent}>{t("realtime.send")}</Button>
            <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.eventLog")}</h5>
            <pre className="playground-realtime-log">{events.join("\n") || t("realtime.empty")}</pre>
          </div>
        </div>
      )}
    </div>
  );
}
