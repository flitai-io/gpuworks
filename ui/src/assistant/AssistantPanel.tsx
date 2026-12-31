import { useCallback, useEffect, useRef, useState, type ClipboardEvent, type DragEvent } from "react";
import Alert02Icon from "@hugeicons/core-free-icons/Alert02Icon";
import SentIcon from "@hugeicons/core-free-icons/SentIcon";
import { useTranslation } from "react-i18next";
import MarkdownContent from "../components/MarkdownContent";
import { AnswerSummary, FindingCards, FitTable, ReasoningTail, StepList } from "../components/AIAssistantParts";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle, type DialogChangeEventDetails } from "@/components/ui/dialog";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Tooltip } from "@/components/ui/tooltip";
import { createHugeIcon } from "@/lib/huge-icon";
import { AutoTextarea } from "../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../ui-kit/consoleIcons";
import { Notice } from "../ui-kit/Notice";
import { Spinner } from "../ui-kit/Spinner";
import { onBrandSelectionStyle } from "../theme/terminalTheme";
import { emptyLive, sameSubject, useAssistant, type AssistantSubject, type AssistantTask, type PageSubject, type Turn } from "./AssistantContext";
import { IMAGE_TYPES, ImagePrepError, prepareImage } from "./images";
import HeldChanges from "./HeldChanges";
import PermissionModeSelect from "./PermissionModeSelect";
import { useFollowLatest } from "./useFollowLatest";
import type { Thread } from "./threads";

const SendIcon = createHugeIcon(SentIcon);
const WarningIcon = createHugeIcon(Alert02Icon);

// Follow-ups each task offers after an answer: what users most often ask
// next, so the next step is a click too.
const followUps: Record<AssistantTask, string[]> = {
  "instance.diagnose": ["fullCommand", "compareHealthy", "withoutChange"],
  "model.fit": ["recommendConfig", "quantized", "longContext"],
  "deployment.unscheduled": ["closestNode", "lowerTP", "freeCards"],
  "node.health": ["confirmHardware", "acceptNew", "thermals"],
  ask: [],
};

// AssistantPanel is the assistant's resident side panel. It does not block
// the page: a user keeps working while an answer streams. Empty, it offers
// the tasks the current page's resources support, leading with what needs
// attention; in a thread, each answer ends with follow-up suggestions and
// the box below continues the thread.
export default function AssistantPanel() {
  const { t } = useTranslation("ai");
  const assistant = useAssistant();
  const { open, setOpen, turns, pageSubjects, imageLimit } = assistant;
  const [draft, setDraft] = useState("");
  const [images, setImages] = useState<string[]>([]);
  const [imageNote, setImageNote] = useState("");
  const [showThreads, setShowThreads] = useState(false);
  const fileInput = useRef<HTMLInputElement>(null);
  const messages = useRef<HTMLDivElement>(null);
  // The dialog removes its content after closing. Remember only the view that
  // was detached, and never apply its position to a different conversation.
  const reading = useRef<{ key: string; top: number; expanded: string[] } | null>(null);
  const readingKey = showThreads ? "threads" : String(turns[0]?.id);
  const attachMessages = useCallback((node: HTMLDivElement | null) => {
    messages.current = node;
    if (!node) return;
    const saved = reading.current;
    if (saved?.key === readingKey) {
      for (const detail of node.querySelectorAll<HTMLDetailsElement>("details[data-turn]")) {
        detail.open = saved.expanded.includes(detail.dataset.turn!);
      }
      node.scrollTop = saved.top;
    }
    reading.current = null;
    return () => {
      const expanded = Array.from(node.querySelectorAll("details[open][data-turn]"), (item) => item.getAttribute("data-turn")!);
      reading.current = { key: readingKey, top: node.scrollTop, expanded };
      messages.current = null;
    };
  }, [readingKey]);
  const [picked, setPicked] = useState<AssistantSubject | null | undefined>(undefined);
  const streaming = turns.some((turn) => turn.answer.status === "streaming");
  // The subject a free question is about: the user's pick, else the page's first.
  const about = picked === undefined ? pageSubjects[0]?.subject : picked ?? undefined;
  const thread = turns[0];
  const { behind, jumpToLatest, onScroll } = useFollowLatest(messages, showThreads ? null : turns, showThreads ? 0 : turns.length);

  // Other right-side drawers (a deployment's or node's detail) step aside
  // while the panel is open, so the answer and what it is about show side by
  // side (styles.css, .assistant-open).
  useEffect(() => {
    document.body.classList.toggle("assistant-open", open);
    return () => document.body.classList.remove("assistant-open");
  }, [open]);

  const send = (question: string, withImages: string[] = []) => {
    if ((!question.trim() && !withImages.length) || streaming) return;
    assistant.ask(question, about, withImages);
    setDraft("");
    setImages([]);
    setImageNote("");
  };

  // attach shrinks and adds images, within the service's per-message limit;
  // a service that takes none says so instead.
  const attach = async (files: File[]) => {
    const pictures = files.filter((file) => file.type.startsWith("image/"));
    if (!pictures.length) return;
    if (!imageLimit) {
      setImageNote(t("panel.imagesOff"));
      return;
    }
    const room = imageLimit.per_message - images.length;
    const notes: string[] = [];
    if (pictures.length > room) notes.push(t("panel.imagesTooMany", { count: imageLimit.per_message }));
    const added: string[] = [];
    for (const file of pictures.slice(0, Math.max(0, room))) {
      try {
        added.push(await prepareImage(file, imageLimit));
      } catch (e) {
        const reason = e instanceof ImagePrepError ? e.reason : "format";
        notes.push(t(`panel.image_${reason}`, { name: file.name, mb: Math.floor(imageLimit.max_bytes / (1 << 20)) }));
      }
    }
    setImages((current) => [...current, ...added].slice(0, imageLimit.per_message));
    setImageNote(notes.join(" "));
  };
  const onPaste = (event: ClipboardEvent) => {
    const files = [...event.clipboardData.files].filter((file) => file.type.startsWith("image/"));
    if (!files.length) return;
    event.preventDefault();
    void attach(files);
  };
  const onDrop = (event: DragEvent) => {
    const files = [...event.dataTransfer.files];
    if (!files.some((file) => file.type.startsWith("image/"))) return;
    event.preventDefault();
    void attach(files);
  };

  // Resident panel: never dismisses on outside clicks or focus leaving to the
  // page/detail drawer, and Escape only closes it when focus is inside it.
  const onOpenChange = (next: boolean, details: DialogChangeEventDetails) => {
    if (next) return;
    if (details.reason === "focus-out" || details.reason === "outside-press") {
      details.cancel();
      return;
    }
    if (details.reason === "escape-key") {
      const target = details.event.target;
      if (!(target instanceof Element && target.closest(".assistant-panel"))) {
        details.cancel();
        details.allowPropagation();
        return;
      }
    }
    setOpen(false);
  };

  return (
    <Dialog open={open} modal={false} disablePointerDismissal onOpenChange={onOpenChange}>
      <DialogContent
        placement="right"
        showCloseButton={false}
        backdropClassName="hidden"
        className="assistant-panel flex flex-col overflow-hidden rounded-none border-l border-border p-0"
        style={{ right: 0, width: "var(--assistant-panel-width)", maxWidth: "100vw" }}
      >
        <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
          <DialogTitle className="flex min-w-0 items-center gap-2 text-body font-semibold text-fg-default">
            <ConsoleIcon.assistant size={16} aria-hidden="true" className="shrink-0" />
            <span>{t("title")}</span>
            <span className="text-label font-normal text-fg-muted">{t("panel.shortcut")}</span>
          </DialogTitle>
          <div className="flex shrink-0 items-center gap-1">
            {streaming && <Button variant="secondary" size="sm" onClick={assistant.stop}>{t("stop")}</Button>}
            <Button variant="ghost" size="sm" iconOnly active={showThreads} title={t("panel.history")} onClick={() => setShowThreads((v) => !v)} aria-label={t("panel.history")} aria-pressed={showThreads}>
              <ConsoleIcon.history />
            </Button>
            {turns.length > 0 && !streaming && (
              <Tooltip content={t("panel.newThread")}>
                <Button variant="ghost" size="sm" iconOnly onClick={() => { assistant.reset(); setPicked(undefined); setShowThreads(false); }} aria-label={t("panel.newThread")}>
                  <ConsoleIcon.add />
                </Button>
              </Tooltip>
            )}
            <Button variant="ghost" size="sm" iconOnly onClick={() => setOpen(false)} aria-label={t("panel.close")}>
              <ConsoleIcon.close />
            </Button>
          </div>
        </div>
        <div className="relative flex min-h-0 flex-1 flex-col">
          <div ref={attachMessages} onScroll={onScroll} data-testid="assistant-messages" className="flex-1 overflow-y-auto p-4">
            {showThreads ? (
              <ThreadList
                threads={assistant.threads}
                current={assistant.threadID}
                disabled={streaming}
                onOpen={(id) => { assistant.openThread(id); setShowThreads(false); }}
                onDelete={assistant.deleteThread}
              />
            ) : thread ? (
              <div className="flex w-full flex-col gap-5">
                {turns.map((turn, i) => (
                  <TurnView key={turn.id} turn={turn} first={i === 0} last={i === turns.length - 1} onFollowUp={send} />
                ))}
              </div>
            ) : (
              <PageTasks subjects={pageSubjects} />
            )}
          </div>
          {behind && (
            <div className="pointer-events-none absolute inset-x-0 bottom-3 flex justify-end pr-4">
              <Button variant="secondary" size="sm" leadingIcon={ConsoleIcon.chevronDown} className="pointer-events-auto shadow-md" onClick={jumpToLatest}>
                {t("panel.jumpToLatest")}
              </Button>
            </div>
          )}
        </div>
        <div className="shrink-0 border-t border-border-subtle p-3" onDragOver={(e) => e.preventDefault()} onDrop={onDrop}>
          {!thread && pageSubjects.length > 0 && (
            <div role="group" aria-label={t("panel.about")} className="mb-2 flex flex-wrap items-center gap-1">
              <span className="text-label text-fg-muted">{t("panel.about")}</span>
              {pageSubjects.map((p) => {
                const selected = sameSubject(about, p.subject);
                return (
                  <Button
                    key={`${p.subject.kind}:${p.subject.label}`}
                    type="button"
                    variant={selected ? "primary" : "tertiary"}
                    size="xs"
                    aria-pressed={selected}
                    onClick={() => setPicked(selected ? null : p.subject)}
                  >
                    {t(`subject.${p.subject.kind}`)} {p.subject.label}
                  </Button>
                );
              })}
            </div>
          )}
          {thread?.subject && (
            <p className="mb-2 mt-0 text-label text-fg-muted">
              {t("panel.threadAbout", { subject: `${t(`subject.${thread.subject.kind}`)} ${thread.subject.label}` })}
            </p>
          )}
          {images.length > 0 && (
            <div className="mb-2 flex flex-wrap gap-2" aria-label={t("panel.attached")}>
              {images.map((url, i) => (
                <div key={i} className="relative">
                  <img src={url} alt={t("panel.imageAlt", { n: i + 1 })} className="h-14 w-14 rounded-md border border-border object-cover" />
                  <Button variant="secondary" size="xs" iconOnly className="absolute -right-2 -top-2" aria-label={t("panel.removeImage", { n: i + 1 })}
                    onClick={() => setImages((all) => all.filter((_, j) => j !== i))}>
                    <ConsoleIcon.close />
                  </Button>
                </div>
              ))}
            </div>
          )}
          {imageNote && <p role="status" className="mb-2 mt-0 text-label text-fg-muted">{imageNote}</p>}
          <PermissionModeSelect />
          <div className="flex w-full items-end gap-1.5">
            {imageLimit && (
              <>
                <input ref={fileInput} type="file" accept={IMAGE_TYPES.join(",")} multiple hidden aria-label={t("panel.attachImage")}
                  onChange={(e) => { void attach([...(e.target.files ?? [])]); e.target.value = ""; }} />
                <Button variant="secondary" size="md" iconOnly title={t("panel.attachHint")} onClick={() => fileInput.current?.click()} disabled={streaming || images.length >= imageLimit.per_message} aria-label={t("panel.attachImage")}>
                  <ConsoleIcon.imageAdd />
                </Button>
              </>
            )}
            <AutoTextarea
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
              onPaste={onPaste}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                  e.preventDefault();
                  send(draft, images);
                }
              }}
              minRows={1}
              maxRows={4}
              className="flex-1 py-1.5"
              placeholder={thread ? t("panel.followUpPlaceholder") : t("panel.askPlaceholder")}
              aria-label={t("panel.input")}
              disabled={streaming}
            />
            <Button variant="primary" size="md" iconOnly onClick={() => send(draft, images)} disabled={streaming || (!draft.trim() && !images.length)} aria-label={t("panel.send")}>
              <SendIcon />
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}

// ThreadList is the account's kept threads, newest first: open one to read
// and continue it, or delete it.
function ThreadList({ threads, current, disabled, onOpen, onDelete }: { threads: Thread[]; current: string | null; disabled: boolean; onOpen: (id: string) => void; onDelete: (id: string) => void }) {
  const { t, i18n } = useTranslation("ai");
  const when = new Intl.DateTimeFormat(i18n.resolvedLanguage === "zh" ? "zh-CN" : "en", { dateStyle: "short", timeStyle: "short" });
  return (
    <section className="flex flex-col gap-2" aria-label={t("panel.history")}>
      <h3 className="m-0 text-sm font-semibold text-fg-default">{t("panel.history")}</h3>
      <p className="m-0 text-xs text-fg-muted">{t("panel.historyHint")}</p>
      {threads.length === 0 ? (
        <p className="m-0 py-6 text-center text-sm text-fg-muted">{t("panel.noThreads")}</p>
      ) : (
        <ul aria-label={t("panel.history")} className="m-0 flex list-none flex-col gap-1 p-0">
          {threads.map((thread) => (
            <li key={thread.id} className={`flex items-center gap-1 rounded-md border px-1 py-1 ${thread.id === current ? "border-border bg-surface-raised" : "border-border-subtle"}`}>
              <button type="button" disabled={disabled} onClick={() => onOpen(thread.id)} aria-current={thread.id === current || undefined}
                className="flex min-w-0 flex-1 cursor-pointer flex-col items-start gap-0.5 rounded-md border-0 bg-transparent px-2 py-1 text-left hover:bg-surface-raised focus-visible:outline-2 focus-visible:outline-focus-ring disabled:cursor-not-allowed disabled:opacity-50">
                <span className="w-full truncate text-sm text-fg-default">{thread.title || t("panel.untitled")}</span>
                <span className="text-xs text-fg-muted">{when.format(thread.updatedAt)}</span>
              </button>
              <Button variant="ghost" size="sm" iconOnly className="hover:text-fg-danger" disabled={disabled && thread.id === current} onClick={() => onDelete(thread.id)} aria-label={t("panel.deleteThread", { title: thread.title })}>
                <ConsoleIcon.delete />
              </Button>
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

// PageTasks is the empty panel: what the current page shows, attention first,
// each with the tasks it supports as buttons.
function PageTasks({ subjects }: { subjects: PageSubject[] }) {
  const { t } = useTranslation("ai");
  const { start } = useAssistant();
  const ordered = [...subjects.filter((s) => s.attention), ...subjects.filter((s) => !s.attention)].filter((s) => s.tasks.length);
  if (ordered.length === 0) {
    return (
      <Empty reason="first-use" scope="section" density="compact">
        <EmptyHeader>
          <EmptyTitle>{t("panel.emptyTitle")}</EmptyTitle>
          <EmptyDescription className="text-label">{t("panel.emptyHint")}</EmptyDescription>
        </EmptyHeader>
      </Empty>
    );
  }
  return (
    <div className="flex w-full flex-col gap-3">
      <span className="font-semibold text-fg-default">{t("panel.onThisPage")}</span>
      {ordered.map((p) => (
        <div key={`${p.subject.kind}:${p.subject.label}`} className="flex w-full flex-col gap-2 rounded-md border border-border-subtle p-3">
          <span className="text-fg-default">{t(`subject.${p.subject.kind}`)} <strong className="font-semibold">{p.subject.label}</strong></span>
          {p.attention && (
            <span className="inline-flex items-center gap-1.5 text-fg-warning">
              <WarningIcon size={14} aria-hidden="true" className="shrink-0" />
              <span>{p.attention}</span>
            </span>
          )}
          <div className="flex flex-wrap gap-2">
            {p.tasks.map((task) => (
              <Button key={task} size="sm" variant={p.attention ? "primary" : "tertiary"} onClick={() => start(task, p.subject)}>
                {t(`task.${task}.action`)}
              </Button>
            ))}
          </div>
        </div>
      ))}
    </div>
  );
}

// TurnView is one question and its answer: the platform's facts first (only
// on a task's first turn), then the streamed answer with its steps.
function TurnView({ turn, first, last, onFollowUp }: { turn: Turn; first: boolean; last: boolean; onFollowUp: (q: string) => void }) {
  const { t } = useTranslation("ai");
  const { retry } = useAssistant();
  const answer = turn.answer;
  const live = "live" in answer ? answer.live : emptyLive;
  const streaming = answer.status === "streaming";
  const confirmed = turn.confirmActions ? t("panel.confirmedTurn", { count: turn.confirmActions.length }) : "";
  return (
    <section aria-label={turn.question || (turn.confirmActions ? confirmed : t(`task.${turn.task}.title`))}>
      <div className="flex w-full flex-col gap-2">
        {turn.images?.length ? (
          <div className="ml-auto flex flex-wrap justify-end gap-2" aria-label={t("panel.attached")}>
            {turn.images.map((url, i) => (
              <img key={i} src={url} alt={t("panel.imageAlt", { n: i + 1 })} className="max-h-32 max-w-40 rounded-md border border-border object-contain" />
            ))}
          </div>
        ) : null}
        {turn.question ? (
          <div
            className="ml-auto max-w-[85%] self-end whitespace-pre-wrap rounded-lg rounded-br-xs px-2.5 py-1.5"
            style={{ ...onBrandSelectionStyle, background: "var(--primary-action)", color: "var(--fg-on-primary-action)" }}
          >
            {turn.question}
          </div>
        ) : turn.confirmActions ? (
          <span className="ml-auto text-label text-fg-muted">{confirmed}</span>
        ) : (
          first && !turn.images?.length && (
            <span className="font-semibold text-fg-default">
              {t(`task.${turn.task}.title`)}
              {turn.subject && <span className="font-normal text-fg-muted"> · {turn.subject.label}</span>}
            </span>
          )
        )}
        {turn.facts.status === "loading" && <Spinner label="" />}
        {turn.facts.status === "error" && <Notice tone="danger" title={turn.facts.message} />}
        {turn.facts.status === "done" && ("findings" in turn.facts.value ? <FindingCards findings={turn.facts.value.findings} /> : <FitTable fit={turn.facts.value.fit} />)}
        {answer.status === "unconfigured" && <Notice tone="info" title={t("configureFirst")} />}
        {streaming && !live.text && (
          <Spinner label={live.reasoning ? t("thinking") : live.steps.length ? t("investigating") : t("loading")} />
        )}
        <StepList steps={live.steps} />
        {streaming && !live.text && live.reasoning && <ReasoningTail text={live.reasoning} label={t("reasoning")} />}
        {live.reasoning && !(streaming && !live.text) && (
          <details data-turn={turn.id}>
            <summary className="cursor-pointer text-label text-fg-muted">{t("reasoning")}</summary>
            <div className="mt-1 whitespace-pre-wrap text-label text-fg-muted">{live.reasoning}</div>
          </details>
        )}
        {live.text && (
          <div aria-live="polite" className="rounded-sm border border-border-subtle bg-surface-raised p-3 text-body text-fg-default
            [&_.markdown-content]:text-fg-default! [&_.markdown-content_:is(h1,h2,h3,h4,h5,h6,strong)]:text-fg-default!
            [&_.markdown-content_blockquote]:text-fg-muted! [&_.markdown-content_a]:text-fg-brand!
            [&_.markdown-content_:is(th,td)]:bg-surface-raised! [&_.markdown-content_th]:text-fg-default!">
            <MarkdownContent content={live.text} />
          </div>
        )}
        {answer.status === "done" && !live.text && <span className="text-fg-muted">{t("empty")}</span>}
        {answer.status === "done" && <AnswerSummary done={answer.done} tools={live.steps.length} />}
        {answer.status === "stopped" && (
          <Notice tone="warning" title={t("stopped")} action={<Button variant="secondary" size="sm" onClick={() => retry(turn.id)}>{t("retry")}</Button>} />
        )}
        {answer.status === "error" && (
          <Notice tone="danger" title={t("requestFailed")} action={<Button variant="secondary" size="sm" onClick={() => retry(turn.id)}>{t("retry")}</Button>}>
            {answer.message}
          </Notice>
        )}
        <HeldChanges turn={turn} last={last} />
        {last && answer.status === "done" && followUps[turn.task].length > 0 && (
          <div className="flex flex-wrap gap-1.5" aria-label={t("panel.followUps")}>
            {followUps[turn.task].map((key) => (
              <Button key={key} variant="tertiary" size="sm" contentSized className="text-left" labelClassName="whitespace-normal" onClick={() => onFollowUp(t(`followUp.${turn.task}.${key}`))}>
                {t(`followUp.${turn.task}.${key}`)}
              </Button>
            ))}
          </div>
        )}
      </div>
    </section>
  );
}
