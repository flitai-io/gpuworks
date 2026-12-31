import CameraVideoIcon from "@hugeicons/core-free-icons/CameraVideoIcon";
import Eraser01Icon from "@hugeicons/core-free-icons/Eraser01Icon";
import Mic01Icon from "@hugeicons/core-free-icons/Mic01Icon";
import PauseIcon from "@hugeicons/core-free-icons/PauseIcon";
import SentIcon from "@hugeicons/core-free-icons/SentIcon";
import type { RefObject } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { createHugeIcon } from "../../lib/huge-icon";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";

const MicIcon = createHugeIcon(Mic01Icon);
const PauseButtonIcon = createHugeIcon(PauseIcon);
const CameraIcon = createHugeIcon(CameraVideoIcon);
const SendIcon = createHugeIcon(SentIcon);
const ClearIcon = createHugeIcon(Eraser01Icon);

export type ConnectionState = "disconnected" | "connecting" | "connected";
export type InteractionMode = "duplex" | "turn";

export interface TranscriptEntry {
  id: number;
  kind: "assistant" | "user" | "system";
  text: string;
}

export interface TurnMetrics {
  firstTextMS?: number;
  firstAudioMS?: number;
  audioSec: number;
}

interface RealtimeVoicePanelProps {
  mode: InteractionMode;
  onModeChange: (mode: InteractionMode) => void;
  state: ConnectionState;
  micUnavailable?: string;
  micActive: boolean;
  requestingMic: boolean;
  onToggleMic: () => void;
  uploadingWav: boolean;
  wavInputRef: RefObject<HTMLInputElement | null>;
  onWavFile: (file?: File) => void;
  supportsCamera: boolean;
  cameraActive: boolean;
  onToggleCamera: () => void;
  videoRef: RefObject<HTMLVideoElement | null>;
  aiSpeaking: boolean;
  micLevel: number;
  metrics: TurnMetrics;
  onCommitTurn: () => void;
  onInterrupt: () => void;
  instructions: string;
  onInstructionsChange: (value: string) => void;
  onApplyInstructions: () => void;
  transcript: TranscriptEntry[];
  onClearTranscript: () => void;
  transcriptEndRef: RefObject<HTMLDivElement | null>;
}

export default function RealtimeVoicePanel(props: RealtimeVoicePanelProps) {
  const { t } = useTranslation("playground");
  const {
    mode,
    onModeChange,
    state,
    micUnavailable,
    micActive,
    requestingMic,
    onToggleMic,
    uploadingWav,
    wavInputRef,
    onWavFile,
    supportsCamera,
    cameraActive,
    onToggleCamera,
    videoRef,
    aiSpeaking,
    micLevel,
    metrics,
    onCommitTurn,
    onInterrupt,
    instructions,
    onInstructionsChange,
    onApplyInstructions,
    transcript,
    onClearTranscript,
    transcriptEndRef,
  } = props;

  return (
    <div className="playground-operation-grid">
      <section>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-body font-medium text-fg-default">{t("realtime.interactionMode")}</span>
          <Segmented
            label={t("realtime.interactionMode")}
            value={mode}
            onChange={(value) => onModeChange(value as InteractionMode)}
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
              onClick={onToggleMic}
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
              onChange={(change) => { onWavFile(change.target.files?.[0]); }}
            />
            {supportsCamera && (
              <Button
                type="button"
                variant={cameraActive ? "destructive" : "secondary"}
                leadingIcon={CameraIcon}
                disabled={!!micUnavailable && !cameraActive}
                onClick={onToggleCamera}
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
              onClick={onCommitTurn}
            >
              {t("realtime.sendReply")}
            </Button>
            <Button
              type="button"
              variant="secondary"
              disabled={state !== "connected" && !aiSpeaking}
              onClick={onInterrupt}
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
              <Button type="button" variant="secondary" size="sm" onClick={onApplyInstructions}>
                {t("realtime.applyInstructions")}
              </Button>
            )}
          </div>
          <AutoTextarea
            id="realtime-instructions"
            aria-label={t("realtime.instructions")}
            placeholder={t("realtime.instructionsPlaceholder")}
            value={instructions}
            onChange={(change) => onInstructionsChange(change.target.value)}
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
            onClick={onClearTranscript}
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
  );
}
