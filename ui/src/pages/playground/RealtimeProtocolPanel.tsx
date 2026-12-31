import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import type { ConnectionState } from "./RealtimeVoicePanel";

export function isAudioDeltaEvent(type: string): boolean {
  return type === "response.audio.delta" || type === "response.output_audio.delta";
}

export function isTextDeltaEvent(type: string): boolean {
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

export function appendEventLog(current: string[], entry: string): string[] {
  const next = [...current, formatEventLogLine(entry)];
  return next.length > MAX_EVENT_LOG_LINES ? next.slice(next.length - MAX_EVENT_LOG_LINES) : next;
}

interface RealtimeProtocolPanelProps {
  state: ConnectionState;
  event: string;
  onEventChange: (value: string) => void;
  onSend: () => void;
  events: string[];
}

export default function RealtimeProtocolPanel({
  state,
  event,
  onEventChange,
  onSend,
  events,
}: RealtimeProtocolPanelProps) {
  const { t } = useTranslation("playground");
  return (
    <div className="playground-realtime-page">
      <div className="flex w-full flex-col gap-4">
        <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.outgoingEvent")}</h5>
        <AutoTextarea
          aria-label={t("realtime.outgoingEvent")}
          value={event}
          onChange={(change) => onEventChange(change.target.value)}
          minRows={4}
        />
        <Button type="button" variant="secondary" className="self-start" disabled={state !== "connected"} onClick={onSend}>
          {t("realtime.send")}
        </Button>
        <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.eventLog")}</h5>
        <pre className="playground-realtime-log">{events.join("\n") || t("realtime.empty")}</pre>
      </div>
    </div>
  );
}
