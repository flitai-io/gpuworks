import Loading01Icon from "@hugeicons/core-free-icons/Loading01Icon";
import { memo } from "react";
import { useTranslation } from "react-i18next";
import CopyButton from "../../components/CopyButton";
import MarkdownContent from "../../components/MarkdownContent";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "../../components/ui/accordion";
import { Badge } from "../../components/ui/badge";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { Notice } from "../../ui-kit/Notice";
import { STREAM_INTERRUPTED_ERROR } from "./api";
import { assistantText } from "./assistantText";
import { ABORTED_ERROR } from "./conversations/streams";
import { safeErrorText } from "./errors";
import { PreviewAction } from "./HtmlPreview";
import { documentPreviewLanguage, PREVIEW_LANGUAGES } from "./previewSandbox";
import type { ChatMessage } from "./types";

const LoadingIcon = createHugeIcon(Loading01Icon);

// Memoized: while a reply streams only its own bubble re-renders.
const MessageBubble = memo(function MessageBubble({ message: item }: { message: ChatMessage }) {
  const { t } = useTranslation("playground");
  const metrics = item.metrics;
  const { content, reasoning } = item.role === "assistant"
    ? assistantText(item.content, item.reasoning, item.streaming)
    : item;
  const errorText = item.error === ABORTED_ERROR
    ? t("pane.generationStopped")
    : item.error === STREAM_INTERRUPTED_ERROR ? t("pane.streamInterrupted") : item.error ? safeErrorText(item.error) : undefined;
  // Token-based values estimated from chunk counts carry a ≈.
  const approx = (value: string) => metrics?.approximate && value !== "—" ? `≈${value}` : value;
  const cachedTokens = item.usage?.prompt_tokens_details?.cached_tokens;
  const promptTokens = item.usage?.prompt_tokens;
  const cacheHit = typeof cachedTokens === "number"
    ? promptTokens ? `${cachedTokens.toLocaleString()} (${Math.round((cachedTokens / promptTokens) * 100)}%)` : cachedTokens.toLocaleString()
    : undefined;
  // The copy action closes the reply, after its last line and metrics, so it
  // stays next to the text however narrow the reply is. While the reply
  // streams an empty slot holds its place, so the metrics row neither wraps
  // nor grows when the button appears.
  const copyReply = item.role !== "assistant" ? null
    : item.streaming ? metrics && <i className="playground-message-copy-slot" aria-hidden />
    : content ? <CopyButton size="xs" className="playground-message-copy" label={t("pane.copyReply")} text={content} />
    : null;
  const documentLanguage = item.role === "assistant" ? documentPreviewLanguage(content) : undefined;
  return (
    <article className={`playground-message is-${item.role}`}>
      {item.role === "assistant" && (
        <div className="playground-message-meta">
          <strong className="text-label font-medium text-fg-muted">{item.model || t("pane.model")}</strong>
          {item.streaming && (
            <span className="inline-flex text-fg-muted" role="status" aria-label={t("conversations.generating")}>
              <LoadingIcon className="motion-safe:animate-spin" size={14} aria-hidden="true" />
            </span>
          )}
        </div>
      )}
      {!!item.attachments?.length && (
        <div className="mb-1 flex flex-wrap gap-1">
          {item.attachments.map((attachment) => (
            <Badge key={attachment.id} color="gray" size="sm">
              {attachment.type === "image" ? t("pane.image") : t("pane.audio")} · {attachment.name}
            </Badge>
          ))}
        </div>
      )}
      {reasoning && (
        <Accordion type="single" collapsible defaultValue="reasoning" className="playground-reasoning mb-2">
          <AccordionItem value="reasoning">
            <AccordionTrigger className="py-1.5">{t("pane.reasoning")}</AccordionTrigger>
            <AccordionContent><MarkdownContent content={reasoning} /></AccordionContent>
          </AccordionItem>
        </Accordion>
      )}
      {content ? (
        <MarkdownContent
          content={documentLanguage ? fencedDocument(content, documentLanguage) : content}
          codeBlockActions={(block) => PREVIEW_LANGUAGES.has(block.language) && (
            // The fence around a whole-document reply is ours, so it is closed
            // from the start; that reply is complete only once it finishes.
            <PreviewAction previewKey={`${item.id}:${block.startOffset}`} language={block.language} code={block.code} complete={(!documentLanguage && block.closed) || !item.streaming} />
          )}
        />
      ) : item.streaming ? <span className="playground-stream-cursor" /> : null}
      {item.interrupted && <Notice tone="info" title={t("pane.interrupted")} />}
      {item.truncated && <Notice tone="warning" title={t("pane.truncated")} />}
      {item.error && <Notice tone={item.error === ABORTED_ERROR ? "info" : "danger"} role="alert" title={errorText} />}
      {(metrics || copyReply) && (
        <div className="playground-metrics">
          {metrics && (
            <>
              <Metric label="TTFT" help={t("metrics.ttft")} value={formatMS(metrics.ttftMS)} />
              <Metric label="TPOT" help={t("metrics.tpot")} value={approx(formatMS(metrics.tpotMS))} />
              <Metric label="TPS" help={t("metrics.tps")} value={approx(formatNumber(metrics.tps))} />
              <Metric label="Prefill" help={t("metrics.prefill")} value={formatNumber(metrics.prefillTPS, " tok/s")} />
              <Metric label="Token" help={t(metrics.approximate ? "metrics.tokensApproximate" : "metrics.tokens")} value={approx((metrics.outputTokens ?? item.usage?.completion_tokens)?.toLocaleString() || "—")} />
              {cacheHit !== undefined && <Metric label="Cache hit" value={cacheHit} />}
              {item.priorityClass && <Metric label={t("metrics.priorityLabel")} help={t("metrics.priority")} value={item.priorityClass} />}
            </>
          )}
          {copyReply}
        </div>
      )}
    </article>
  );
});

export default MessageBubble;

/**
 * fencedDocument shows a reply that is itself an HTML document or an SVG
 * image the way a fenced block of that language shows: in a code block whose
 * header carries the language and the preview button. The fence is longer
 * than any backtick run in the reply, so nothing in it can close the block.
 */
function fencedDocument(content: string, language: string): string {
  const longest = Math.max(0, ...(content.match(/`+/g) ?? []).map((run) => run.length));
  const fence = "`".repeat(Math.max(3, longest + 1));
  return `${fence}${language}\n${content.trim()}\n${fence}`;
}

function Metric({ label, value, help }: { label: string; value: string; help?: string }) {
  const body = <span><small>{label}</small><strong>{value}</strong></span>;
  return help ? <Tooltip content={help}>{body}</Tooltip> : body;
}

function formatMS(value?: number): string {
  if (value === undefined || !Number.isFinite(value)) return "—";
  return value >= 1000 ? `${(value / 1000).toFixed(2)}s` : `${value.toFixed(0)}ms`;
}

function formatNumber(value?: number, suffix = ""): string {
  return value === undefined || !Number.isFinite(value) ? "—" : `${value.toFixed(1)}${suffix}`;
}
