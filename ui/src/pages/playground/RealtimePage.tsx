import { useEffect, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import EmptyState from "../../components/EmptyState";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { message } from "../../ui-kit/feedback";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { modelsForOperation, operationOf } from "./operations";
import RequestDrawer from "./RequestDrawer";
import SleepNotice from "./SleepNotice";
import type { PlaygroundCatalog } from "./types";
import UnsupportedModel from "./UnsupportedModel";

export default function RealtimePage({ catalog }: { catalog: PlaygroundCatalog }) {
  const { t } = useTranslation("playground");
  const [searchParams, setSearchParams] = useSearchParams();
  const models = modelsForOperation(catalog.models, "openai.realtime");
  const requested = searchParams.get("model") || "";
  const model = requested || models[0]?.id || "";
  const operation = operationOf(models.find((item) => item.id === model), "openai.realtime");
  const [state, setState] = useState<"disconnected" | "connecting" | "connected">("disconnected");
  const defaultEvent = JSON.stringify({ type: "session.update", model, session: {} });
  const [event, setEvent] = useState(defaultEvent);
  const [events, setEvents] = useState<string[]>([]);
  const socketRef = useRef<WebSocket>(undefined);

  useEffect(() => {
    const next = new URLSearchParams(searchParams);
    next.set("operation", "openai.realtime");
    if (model) next.set("model", model); else next.delete("model");
    if (next.toString() !== searchParams.toString()) setSearchParams(next, { replace: true });
  }, [model, searchParams, setSearchParams]);
  useEffect(() => setEvent(defaultEvent), [defaultEvent]);
  useEffect(() => () => socketRef.current?.close(), []);

  const connect = () => {
    if (!operation || !model || socketRef.current) return;
    const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
    const url = `${protocol}//${window.location.host}/api/v1/playground${operation.endpoint}?model=${encodeURIComponent(model)}`;
    setState("connecting");
    setEvents([]);
    const socket = new WebSocket(url);
    socketRef.current = socket;
    socket.onopen = () => { setState("connected"); setEvents((current) => [...current, t("realtime.connected")]); };
    socket.onmessage = (incoming) => setEvents((current) => [...current, typeof incoming.data === "string" ? incoming.data : t("realtime.binaryEvent")]);
    socket.onerror = () => setEvents((current) => [...current, t("realtime.connectionError")]);
    socket.onclose = () => { socketRef.current = undefined; setState("disconnected"); setEvents((current) => [...current, t("realtime.disconnected")]); };
  };
  const disconnect = () => socketRef.current?.close();
  const send = () => {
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
    <div className="playground-realtime-page">
      <div className="flex w-full flex-col gap-4">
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
            ? <Button type="button" variant="primary" onClick={connect}>{t("realtime.connect")}</Button>
            : <Button type="button" variant="destructive" onClick={disconnect}>{t("realtime.disconnect")}</Button>}
        </div>
        <SleepNotice model={models.find((item) => item.id === model)} />
        <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.outgoingEvent")}</h5>
        <AutoTextarea aria-label={t("realtime.outgoingEvent")} value={event} onChange={(change) => setEvent(change.target.value)} minRows={4} />
        <Button type="button" variant="secondary" className="self-start" disabled={state !== "connected"} onClick={send}>{t("realtime.send")}</Button>
        <h5 className="m-0 text-body font-medium text-fg-default">{t("realtime.eventLog")}</h5>
        <pre className="playground-realtime-log">{events.join("\n") || t("realtime.empty")}</pre>
      </div>
    </div>
  );
}
