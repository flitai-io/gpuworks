import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { apiResponseError } from "../../apiError";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { message } from "../../ui-kit/feedback";
import { SideDrawer } from "../../ui-kit/SideDrawer";
import type { PlaygroundOperation } from "./types";

export default function RequestDrawer({ operation, model, body, onSend, description }: { description?: string; operation?: PlaygroundOperation; model: string; body: Record<string, unknown>; onSend: (raw: string) => void }) {
  const { t } = useTranslation("playground");
  const [open, setOpen] = useState(false);
  const [raw, setRaw] = useState("");
  const presetKey = `playground.presets.${model}.${operation?.type || ""}`;
  const targetKey = `${model}\0${operation?.type ?? ""}\0${operation?.endpoint ?? ""}`;
  const serializedBody = open ? JSON.stringify(body, null, 2) : "";
  const wasOpenRef = useRef(false);
  const lastTargetRef = useRef(targetKey);
  const syncedImages = useRef<unknown>(undefined);
  const images = operation?.renderer === "decision" ? body.images : undefined;
  const dirtyRef = useRef(false);
  // A skeleton belongs to one draft, including when the same model is reopened.
  const pendingSkeleton = useRef<symbol | undefined>(undefined);
  useLayoutEffect(() => () => { pendingSkeleton.current = undefined; }, [open, targetKey]);

  useEffect(() => {
    if (!open) {
      wasOpenRef.current = false;
      dirtyRef.current = false;
      return;
    }
    const justOpened = !wasOpenRef.current;
    const targetChanged = lastTargetRef.current !== targetKey;
    wasOpenRef.current = true;
    lastTargetRef.current = targetKey;
    if (justOpened || targetChanged) {
      dirtyRef.current = false;
    }
    if (!dirtyRef.current) {
      syncedImages.current = images;
      setRaw(serializedBody);
      return;
    }
    // FileReader may finish mid-edit. Retry incomplete JSON on the next edit,
    // and leave a manually changed or removed images field alone.
    if (!Array.isArray(images) || images === syncedImages.current) return;
    let draft;
    try {
      draft = JSON.parse(raw);
    } catch {
      return;
    }
    if (!draft || typeof draft !== "object" || Array.isArray(draft)) return;
    if (JSON.stringify(draft.images) === JSON.stringify(syncedImages.current)) {
      setRaw(JSON.stringify({ ...draft, images }, null, 2));
    }
    syncedImages.current = images;
  }, [open, targetKey, serializedBody, images, raw]);

  if (!operation || !model) return null;

  const savePreset = () => {
    try {
      localStorage.setItem(presetKey, raw);
      message.success(t("requestDrawer.presetSaved"));
    } catch {
      message.error(t("requestDrawer.presetSaveFailed"));
    }
  };
  const loadPreset = () => {
    const value = localStorage.getItem(presetKey);
    if (value) {
      pendingSkeleton.current = undefined;
      dirtyRef.current = true;
      setRaw(value);
    } else {
      message.info(t("requestDrawer.noPreset"));
    }
  };
  const skeleton = async () => {
    const route = operation.discovery?.find((item) => item.endpoint === "/openapi.json");
    if (!route) return;
    const request = Symbol();
    pendingSkeleton.current = request;
    try {
      const response = await fetch(`/api/v1/playground/openapi.json?model=${encodeURIComponent(model)}`, { credentials: "include" });
      if (!response.ok) throw await apiResponseError(response, "OpenAPI discovery failed");
      const schema = await response.json() as any;
      if (pendingSkeleton.current !== request) return;
      const declared = schema.paths?.[operation.endpoint]?.post?.requestBody?.content?.["application/json"]?.schema;
      const content = resolveOpenAPISchema(schema, declared);
      const skeletonBody: Record<string, unknown> = { ...body };
      for (const name of content?.required || []) {
        if (skeletonBody[name] === undefined) skeletonBody[name] = name === "model" ? model : "";
      }
      skeletonBody.model = model;
      dirtyRef.current = true;
      setRaw(JSON.stringify(skeletonBody, null, 2));
    } catch (error) {
      if (pendingSkeleton.current === request) message.error((error as Error).message);
    }
  };

  return (
    <>
      <Button type="button" variant="secondary" onClick={() => setOpen(true)} aria-label={t("requestDrawer.button")}>
        {t("requestDrawer.button")}
      </Button>
      <SideDrawer
        open={open}
        title={t("requestDrawer.title")}
        width={680}
        onClose={() => setOpen(false)}
        extra={(
          <>
            <Button type="button" variant="secondary" size="sm" onClick={() => void skeleton()}>{t("requestDrawer.skeleton")}</Button>
            <Button type="button" variant="secondary" size="sm" onClick={savePreset}>{t("requestDrawer.savePreset")}</Button>
            <Button type="button" variant="secondary" size="sm" onClick={loadPreset}>{t("requestDrawer.loadPreset")}</Button>
            <Button type="button" variant="primary" size="sm" onClick={() => { onSend(raw); setOpen(false); }}>{t("requestDrawer.send")}</Button>
          </>
        )}
      >
        <div className="flex w-full flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <Badge size="sm">{operation.mode === "realtime" ? "GET" : "POST"}</Badge>
            <code className="font-mono text-label text-fg-default">{operation.endpoint}</code>
          </div>
          {description && <p className="m-0 text-body text-fg-muted">{description}</p>}
          <AutoTextarea
            aria-label={t("requestDrawer.rawBody")}
            className="font-mono"
            value={raw}
            onChange={(event) => {
              pendingSkeleton.current = undefined;
              dirtyRef.current = true;
              setRaw(event.target.value);
            }}
            minRows={16}
            maxRows={24}
          />
        </div>
      </SideDrawer>
    </>
  );
}

function resolveOpenAPISchema(document: any, schema: any): any {
  if (!schema?.$ref || typeof schema.$ref !== "string" || !schema.$ref.startsWith("#/")) return schema;
  return schema.$ref.slice(2).split("/").reduce((value: any, token: string) => value?.[token.split("~1").join("/").split("~0").join("~")], document);
}
