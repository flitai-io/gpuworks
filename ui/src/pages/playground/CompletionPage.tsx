import UnsupportedModel from "./UnsupportedModel";
import RequestDrawer from "./RequestDrawer";
import { composeRequest } from "./compose";
import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import EmptyState from "../../components/EmptyState";
import { Button } from "../../components/ui/button";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { Notice } from "../../ui-kit/Notice";
import { NumberInput } from "../../ui-kit/NumberInput";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { invokeJSON, STREAM_INTERRUPTED_ERROR, streamCompletion } from "./api";
import { modelsForOperation, operationOf } from "./operations";
import type { PlaygroundCatalog, PlaygroundOperation, Usage } from "./types";

const OPERATION = "openai.completions";
const DEFAULT_PROMPT = "The capital of France is";

// The text of a non-streamed completion reply (choices[0].text).
function replyText(reply: unknown): string {
  const choices = (reply as { choices?: Array<{ text?: unknown }> } | undefined)?.choices;
  return typeof choices?.[0]?.text === "string" ? choices[0].text : "";
}

// CompletionPage sends a raw prompt to a model that declares text completion
// (/v1/completions) and shows its continuation: no chat template is applied,
// so the prompt is whatever format the model expects.
export default function CompletionPage({ catalog }: { catalog: PlaygroundCatalog }) {
  const { t } = useTranslation("playground");
  const [search, setSearch] = useSearchParams();
  const models = useMemo(() => modelsForOperation(catalog.models, OPERATION), [catalog.models]);
  const requested = search.get("model") || "";
  const modelID = requested || models[0]?.id || "";
  const operation = operationOf(models.find((item) => item.id === modelID), OPERATION);
  const [prompt, setPrompt] = useState(DEFAULT_PROMPT);
  const [maxTokens, setMaxTokens] = useState<number | null>(256);
  const [text, setText] = useState("");
  const [usage, setUsage] = useState<Usage>();
  const [error, setError] = useState<string>();
  const [running, setRunning] = useState(false);
  const abort = useRef<AbortController>(undefined);

  useEffect(() => {
    const next = new URLSearchParams(search);
    next.set("operation", OPERATION);
    if (modelID) next.set("model", modelID); else next.delete("model");
    if (next.toString() !== search.toString()) setSearch(next, { replace: true });
  }, [modelID, search, setSearch]);
  useEffect(() => () => abort.current?.abort(), []);
  // A model that needs a particular format (PLaMo 2 Translate's tagged
  // prompt) declares a working one: start from it whenever that model is
  // picked, so a first Generate already shows what the model does.
  const declaredPrompt = operation?.example_input?.prompt;
  const promptModel = useRef<string | undefined>(undefined);
  useEffect(() => {
    if (!operation || promptModel.current === modelID) return;
    promptModel.current = modelID;
    setPrompt(declaredPrompt ?? DEFAULT_PROMPT);
    setText(""); setUsage(undefined); setError(undefined);
  }, [modelID, declaredPrompt, operation]);

  const effectiveMaxTokens = Math.min(32768, Math.max(1, maxTokens ?? 1));
  const body = (op: PlaygroundOperation) => composeRequest(op, modelID, { prompt, max_tokens: effectiveMaxTokens }, {});

  const run = async (op: PlaygroundOperation, request: Record<string, unknown>) => {
    abort.current?.abort();
    const controller = new AbortController();
    abort.current = controller;
    setRunning(true); setText(""); setUsage(undefined); setError(undefined);
    try {
      if (op.mode === "sync") {
        const reply = await invokeJSON(op, modelID, { ...request, stream: false }, controller.signal);
        setText(replyText(reply));
        setUsage((reply as { usage?: Usage }).usage);
      } else {
        const result = await streamCompletion(op, request, (piece) => setText((current) => current + piece), controller.signal);
        setUsage(result.usage);
      }
    } catch (next) {
      if (!controller.signal.aborted) {
        const message = (next as Error).message;
        setError(message === STREAM_INTERRUPTED_ERROR ? t("pane.streamInterrupted") : message);
      }
    } finally {
      if (abort.current === controller) setRunning(false);
    }
  };

  return <div className="playground-operation-page">
    <div className="playground-operation-toolbar flex flex-wrap items-center gap-2">
      <RequestDrawer operation={operation} model={modelID} body={operation ? body(operation) : {}} onSend={(raw) => { if (operation) void run(operation, JSON.parse(raw) as Record<string, unknown>); }} />
      <div className="playground-model-select">
        <OptionSelect
          key={operation ? "available" : "unavailable"}
          aria-label={t("completion.modelPlaceholder")}
          onKeyDownCapture={(event) => {
            if (event.key.length !== 1 || event.key === " " || event.altKey || event.ctrlKey || event.metaKey || event.nativeEvent.isComposing) return;
            event.stopPropagation();
            event.preventDefault();
            if (event.currentTarget.getAttribute("aria-expanded") !== "true") event.currentTarget.click();
          }}
          value={modelID || undefined}
          placeholder={t("completion.modelPlaceholder")}
          options={models.map((item) => ({ value: item.id, label: item.label }))}
          onChange={(value) => {
            const next = new URLSearchParams(search);
            next.set("model", value);
            setSearch(next, { replace: true });
          }}
        />
      </div>
    </div>
    {requested && !operation ? <UnsupportedModel modelID={requested} models={catalog.models} /> : !models.length ? <EmptyState description={t("completion.noModels")} /> : <div className="playground-operation-grid">
      <section>
        <h5 className="m-0 text-body font-medium text-fg-default"><label htmlFor="playground-completion-prompt">{t("completion.prompt")}</label></h5>
        <AutoTextarea
          id="playground-completion-prompt"
          value={prompt}
          onChange={(event) => setPrompt(event.target.value)}
          minRows={6}
          onKeyDown={(event) => {
            if (event.key === "Enter" && (event.ctrlKey || event.metaKey) && !event.nativeEvent.isComposing && event.keyCode !== 229 && operation && prompt.trim() && !running) {
              event.preventDefault();
              void run(operation, body(operation));
            }
          }}
        />
        <span className="text-label text-fg-muted">{t("completion.hint")}</span>
        <div className="flex items-center gap-2">
          <label htmlFor="playground-completion-max-tokens" className="text-body text-fg-default">{t("completion.maxTokens")}</label>
          <NumberInput
            id="playground-completion-max-tokens"
            className="w-28"
            min={1}
            max={32768}
            value={maxTokens}
            onChange={(value) => setMaxTokens(value)}
            onBlur={() => setMaxTokens((current) => (current == null || current < 1 ? 1 : current))}
          />
        </div>
        <div className="flex items-center gap-2">
          <Button
            type="button"
            variant="primary"
            loading={running}
            disabled={!prompt.trim() || !operation}
            onClick={() => { if (operation) void run(operation, body(operation)); }}
          >
            {t("completion.run")}
          </Button>
          {running && (
            <Button
              type="button"
              variant="secondary"
              onClick={() => { abort.current?.abort(); setRunning(false); }}
            >
              {t("completion.stop")}
            </Button>
          )}
        </div>
      </section>
      <section>
        <h5 className="m-0 text-body font-medium text-fg-default">{t("completion.result")}</h5>
        {error && <Notice tone="danger" role="alert" title={error} />}
        {text ? <pre>{text}</pre> : !error && <EmptyState compact description={t("completion.empty")} />}
        {usage && <span className="text-label text-fg-muted">{t("completion.usage", { prompt: usage.prompt_tokens ?? 0, completion: usage.completion_tokens ?? 0 })}</span>}
      </section>
    </div>}
  </div>;
}
