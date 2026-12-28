import Loading01Icon from "@hugeicons/core-free-icons/Loading01Icon";
import Mic01Icon from "@hugeicons/core-free-icons/Mic01Icon";
import SentIcon from "@hugeicons/core-free-icons/SentIcon";
import { supportsChatInput, unsupportedChatInput } from "./inputModalities";
import { historyMessages } from "./conversations/history";
import { userContent } from "./api";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { api as platformAPI } from "../../api";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Popover, PopoverContent, PopoverFooter, PopoverTitle } from "../../components/ui/popover";
import { Skeleton } from "../../components/ui/skeleton";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { Segmented } from "../../ui-kit/Segmented";
import { usePlaygroundPriorityClasses } from "./priorityClasses";
import ChatPane from "./ChatPane";
import ConversationSidebar from "./ConversationSidebar";
import { useConversationListCollapse } from "./useConversationListCollapse";
import { isEmpty, MAX_COLUMNS, type ConversationMode } from "./conversations/model";
import type { SendResult } from "./conversations/store";
import { useConversations } from "./conversations/useConversations";
import { HtmlPreviewProvider } from "./HtmlPreview";
import { useExampleInput } from "./exampleInput";
import { catalogParameters, chatRequestDefaults, modelSwitchParameters } from "./catalogParameters";
import { HTTP1_STREAM_LIMIT, MULTIPLEXED_STREAM_LIMIT } from "./streamLimit";
import type { Attachment, PlaygroundCatalog } from "./types";
import { useTranslation } from "react-i18next";

const LoadingIcon = createHugeIcon(Loading01Icon);
const MicIcon = createHugeIcon(Mic01Icon);
const SendIcon = createHugeIcon(SentIcon);

export default function ChatPage({ catalog, onCatalogChanged }: { catalog: PlaygroundCatalog; onCatalogChanged: () => void }) {
  const { t } = useTranslation("playground");
  const { t: tCommon } = useTranslation("common");
  const [store, state] = useConversations();
  const priorityClasses = usePlaygroundPriorityClasses();
  const [searchParams, setSearchParams] = useSearchParams();
  const [attachments, setAttachments] = useState<Attachment[]>([]);
  const [limited, setLimited] = useState<Extract<SendResult, { status: "limited" }>>();
  const [pendingMode, setPendingMode] = useState<ConversationMode>();
  const [collapsed, collapse] = useConversationListCollapse();
  // One follow state for the whole page: scrolling up in any column means
  // the user is reading, so every column stops jumping to the newest token.
  const [follow, setFollow] = useState(true);
  const stopFollowing = useCallback(() => setFollow(false), []);
  const inputRef = useRef<HTMLTextAreaElement | null>(null);
  const modeRef = useRef<HTMLDivElement | null>(null);
  const handledModel = useRef<string>(undefined);
  const queryModel = searchParams.get("model") || undefined;
  const streamOptions = useMemo(() => catalog.stream_options || [], [catalog.stream_options]);
  const chatModels = useMemo(() => catalog.models.filter((model) => model.operations.some((operation) => operation.type === "openai.chat")), [catalog.models]);
  const streamOptionsFor = (modelID: string) => {
    const unsupported = chatModels.find((model) => model.id === modelID)?.unsupported_stream_options;
    return unsupported?.length ? streamOptions.filter((option) => !unsupported.includes(option.name)) : streamOptions;
  };
  const current = state.conversations.find((conversation) => conversation.id === state.currentID);
  const firstModel = current?.columns[0]?.model;
  // An empty conversation starts from the text its model declares a request
  // needs (example_input.message, such as Unlimited-SVG's "<image> SVG:").
  const exampleMessage = current && isEmpty(current)
    ? chatModels.find((model) => model.id === firstModel)?.operations.find((operation) => operation.type === "openai.chat")?.example_input?.message
    : undefined;
  const [prompt, setPrompt] = useExampleInput(exampleMessage, "", current?.id);
  const switchParameters = useMemo(() => modelSwitchParameters(chatModels, catalog.parameters, streamOptions), [chatModels, catalog.parameters, streamOptions]);
  const modelsAvailable = !!current?.columns.every((column) => chatModels.some((model) => model.id === column.model));

  useEffect(() => {
    let alive = true;
    platformAPI.me()
      .then((user) => { if (alive) void store.start(user.id); })
      .catch(() => { if (alive) void store.start(0); });
    return () => { alive = false; };
  }, [store]);
  useEffect(() => {
    const model = queryModel || chatModels[0]?.id || "";
    store.ensureConversation({ model, parameters: catalogParameters(catalog.parameters, streamOptions, chatRequestDefaults(chatModels.find((item) => item.id === model))) });
  }, [store, state.status, state.currentID, queryModel, chatModels, catalog.parameters, streamOptions]);
  // ?model= names the model to show (a link from a deployment); afterwards
  // the URL follows the first column of the open conversation.
  useEffect(() => {
    if (state.status !== "ready" || !current) return;
    if (queryModel && queryModel !== handledModel.current) {
      handledModel.current = queryModel;
      store.openModel(queryModel, switchParameters);
      return;
    }
    if (firstModel && firstModel !== queryModel) {
      handledModel.current = firstModel;
      const next = new URLSearchParams(searchParams);
      next.set("model", firstModel);
      setSearchParams(next, { replace: true });
    }
  }, [state.status, current, firstModel, queryModel, searchParams, setSearchParams, store, switchParameters]);

  const supportsInput = (modality: string) => !!current?.columns.every((column) =>
    supportsChatInput(chatModels.find((model) => model.id === column.model), modality));
  const inputWarning = (modelID: string, modality: string) => {
    const model = chatModels.find((entry) => entry.id === modelID);
    return t("chat.unsupportedInput", { model: model?.label || modelID, modality,
      supported: model?.input_modalities?.join(", ") || "?" });
  };
  const disabledInputReason = (modality: string) => {
    const column = current?.columns.find((item) => !supportsChatInput(chatModels.find((model) => model.id === item.model), modality));
    return column ? inputWarning(column.model, modality) : undefined;
  };
  const submit = () => {
    if (!prompt.trim() && !attachments.length) return;
    if (!modelsAvailable) { message.warning(t("chat.selectAvailableModel")); return; }
    for (const column of current?.columns || []) {
      const modality = unsupportedChatInput(chatModels.find((model) => model.id === column.model), [
        ...historyMessages(column), { role: "user", content: userContent(prompt, attachments) },
      ]);
      if (modality) { message.warning(inputWarning(column.model, modality)); return; }
    }
    const result = store.send(prompt, attachments, streamOptionsFor, chatModels);
    if (result.status === "limited") { setLimited(result); return; }
    if (result.status === "busy") { message.warning(t("chat.busyElsewhere")); return; }
    if (result.status === "invalid") { if (result.error) message.error(result.error); return; }
    setLimited(undefined);
    setPrompt("");
    setAttachments([]);
    // A new question means the user is waiting for its answer.
    setFollow(true);
    inputRef.current?.focus();
  };
  const addFiles = async (files: FileList | null, type: "image" | "audio") => {
    if (!files?.length) return;
    if (!supportsInput(type)) {
      const column = current?.columns.find((item) => !supportsChatInput(chatModels.find((model) => model.id === item.model), type));
      if (column) message.warning(inputWarning(column.model, type));
      return;
    }
    try {
      const next = await Promise.all(Array.from(files).map(async (file) => ({
        id: `${Date.now()}-${file.name}-${Math.random()}`,
        name: file.name,
        type,
        dataURL: await readDataURL(file, t("chat.fileReadFailed", { name: file.name })),
      } satisfies Attachment)));
      setAttachments((items) => [...items, ...next].slice(0, 6));
    } catch (error) {
      message.error((error as Error).message);
    }
  };
  const switchMode = (mode: ConversationMode) => {
    if (!current || mode === current.mode) return;
    if (isEmpty(current)) store.setMode(mode);
    else setPendingMode(mode);
  };

  if (state.status !== "ready" || !current) {
    return (
      <div className="playground-chat-page" aria-busy="true">
        <div className="flex w-full flex-col gap-3 p-4">
          <Skeleton className="h-5 w-1/3" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-full" />
          <Skeleton className="h-4 w-2/3" />
        </div>
      </div>
    );
  }
  const compare = current.mode === "compare";
  const selectedModels = current.columns.map((column) => column.model).filter(Boolean);
  const duplicateModels = compare && new Set(selectedModels).size < selectedModels.length;
  const columns = current.columns.length;
  const lastColumn = current.columns[columns - 1];
  return (
    <HtmlPreviewProvider allowNetwork={catalog.html_preview?.allow_network ?? false}>
      <div className="playground-chat-page">
        <ConversationSidebar
          store={store}
          conversations={state.conversations}
          currentID={state.currentID}
          persistent={state.persistent}
          models={catalog.models}
          collapsed={collapsed}
          onCollapse={collapse}
        />
        <div className="playground-chat-main">
          <div className="playground-chat-controls">
            <div className="flex flex-wrap items-center gap-3">
              <div ref={modeRef} className="inline-flex">
                <Segmented
                  label={t("page.chat")}
                  value={current.mode}
                  onChange={(value) => switchMode(value as ConversationMode)}
                  options={[{ label: t("chat.single"), value: "single" }, { label: t("chat.compare"), value: "compare" }]}
                />
              </div>
              <Popover open={!!pendingMode} onOpenChange={(open) => { if (!open) setPendingMode(undefined); }}>
                <PopoverContent anchor={modeRef} finalFocus={() => modeRef.current?.querySelector<HTMLElement>('[aria-selected="true"]') ?? false}>
                  <PopoverTitle>{t(pendingMode === "compare" ? "chat.toCompareConfirm" : "chat.toSingleConfirm")}</PopoverTitle>
                  <PopoverFooter>
                    <Button type="button" variant="ghost" onClick={() => setPendingMode(undefined)}>
                      {t("conversations.cancel")}
                    </Button>
                    <Button
                      type="button"
                      variant="primary"
                      onClick={() => { if (pendingMode) store.setMode(pendingMode); setPendingMode(undefined); }}
                    >
                      {t("chat.newConversation")}
                    </Button>
                  </PopoverFooter>
                </PopoverContent>
              </Popover>
              {compare && (
                <div className="flex items-center gap-1">
                  <span className="text-body text-fg-muted">{t("chat.columns")}</span>
                  {columns >= MAX_COLUMNS ? (
                    <Tooltip content={t("chat.maxColumns")}>
                      <span tabIndex={0} className="inline-flex">
                        <Button
                          type="button"
                          variant="tertiary"
                          size="sm"
                          iconOnly
                          disabled
                          aria-label={t("chat.addColumn")}
                        >
                          <ConsoleIcon.add />
                        </Button>
                      </span>
                    </Tooltip>
                  ) : (
                    <Tooltip content={t("chat.addColumn")}>
                      <Button
                        type="button"
                        variant="tertiary"
                        size="sm"
                        iconOnly
                        onClick={() => store.addColumn()}
                        aria-label={t("chat.addColumn")}
                      >
                        <ConsoleIcon.add />
                      </Button>
                    </Tooltip>
                  )}
                  {columns <= 2 ? (
                    <Tooltip content={t("chat.minColumns")}>
                      <span tabIndex={0} className="inline-flex">
                        <Button
                          type="button"
                          variant="tertiary"
                          size="sm"
                          iconOnly
                          disabled
                          aria-label={t("chat.removeColumn")}
                        >
                          <ConsoleIcon.close />
                        </Button>
                      </span>
                    </Tooltip>
                  ) : lastColumn.messages.length > 0 ? (
                    <Tooltip content={t("chat.removeColumn")}>
                      <span className="inline-flex">
                        <ConfirmPopover
                          destructive
                          title={t("chat.removeColumnConfirm", { number: columns })}
                          confirmText={t("chat.removeColumn")}
                          cancelText={t("conversations.cancel")}
                          onConfirm={() => store.removeColumn()}
                          trigger={
                            <Button
                              type="button"
                              variant="tertiary"
                              size="sm"
                              iconOnly
                              aria-label={t("chat.removeColumn")}
                            >
                              <ConsoleIcon.close />
                            </Button>
                          }
                        />
                      </span>
                    </Tooltip>
                  ) : (
                    <Tooltip content={t("chat.removeColumn")}>
                      <Button
                        type="button"
                        variant="tertiary"
                        size="sm"
                        iconOnly
                        onClick={() => store.removeColumn()}
                        aria-label={t("chat.removeColumn")}
                      >
                        <ConsoleIcon.close />
                      </Button>
                    </Tooltip>
                  )}
                </div>
              )}
            </div>
            <div className="flex items-center gap-3">
              <label className="inline-flex cursor-pointer items-center gap-2 text-body text-fg-default">
                <Checkbox checked={follow} onCheckedChange={(checked) => setFollow(checked === true)} />
                <span>{t("chat.followLatest")}</span>
              </label>
              <Tooltip content={t("chat.clearTitle")}>
                <Button type="button" variant="tertiary" size="sm" leadingIcon={ConsoleIcon.delete} onClick={() => store.clear()}>
                  {t("chat.clear")}
                </Button>
              </Tooltip>
            </div>
          </div>
          <div className={`playground-chat-grid columns-${columns}`}>
            {current.columns.map((column, index) => (
              <ChatPane
                key={column.id}
                store={store}
                column={column}
                models={catalog.models}
                definitions={catalog.parameters}
                streamOptions={streamOptionsFor(column.model)}
                number={compare ? index + 1 : undefined}
                onCatalogChanged={onCatalogChanged}
                follow={follow}
                onScrollAway={stopFollowing}
                priorityClasses={priorityClasses}
              />
            ))}
          </div>
          {duplicateModels && (
            <Notice
              className="playground-limit-alert"
              tone="warning"
              title={t("chat.sharedModelTitle")}
            >
              {t("chat.sharedModelDescription")}
            </Notice>
          )}
          {limited && (
            <Notice
              className="playground-limit-alert"
              tone="warning"
              role="alert"
              title={t("chat.limitTitle", { limit: limited.limit })}
              action={
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  iconOnly
                  aria-label={tCommon("actions.close")}
                  onClick={() => setLimited(undefined)}
                >
                  <ConsoleIcon.close />
                </Button>
              }
            >
              {state.limit.multiplexed ? t("chat.limitWait") : t("chat.limitHttp1", { limit: HTTP1_STREAM_LIMIT, multiplexed: MULTIPLEXED_STREAM_LIMIT })}
            </Notice>
          )}
          <div className="playground-composer">
            {!!attachments.length && (
              <div className="playground-attachments flex flex-wrap gap-1.5">
                {attachments.map((attachment) => (
                  <Badge key={attachment.id} color="gray" size="sm">
                    <span className="inline-flex items-center gap-1">
                      <span>{attachment.type === "image" ? t("chat.image") : t("chat.audio")} · {attachment.name}</span>
                      <Button
                        type="button"
                        variant="ghost"
                        size="xs"
                        iconOnly
                        className="size-4"
                        aria-label={tCommon("actions.close")}
                        onClick={() => setAttachments((items) => items.filter((item) => item.id !== attachment.id))}
                      >
                        <ConsoleIcon.close />
                      </Button>
                    </span>
                  </Badge>
                ))}
              </div>
            )}
            <AutoTextarea
              id="playground-chat-input"
              name="playground-chat-input"
              aria-label={t("chat.inputAria")}
              ref={inputRef}
              variant="ghost"
              className="border-0 bg-transparent px-1 py-1 shadow-none hover:bg-transparent focus-visible:border-transparent focus-visible:ring-0"
              minRows={2}
              maxRows={6}
              value={prompt}
              placeholder={compare ? t("chat.comparePlaceholder", { count: columns }) : t("chat.placeholder")}
              onChange={(event) => setPrompt(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent.isComposing && event.keyCode !== 229) {
                  event.preventDefault();
                  submit();
                }
              }}
            />
            <div className="playground-composer-actions">
              <div className="flex items-center gap-0.5">
                <FilePicker disabled={!supportsInput("image")} disabledReason={disabledInputReason("image")} accept="image/*" title={t("chat.addImage")} icon={<ConsoleIcon.imageAdd />} onFiles={(files) => addFiles(files, "image")} />
                <FilePicker disabled={!supportsInput("audio")} disabledReason={disabledInputReason("audio")} accept="audio/*" title={t("chat.addAudio")} icon={<MicIcon />} onFiles={(files) => addFiles(files, "audio")} />
              </div>
              <div className="flex items-center gap-2.5">
                {!!state.running && (
                  <Badge
                    className="playground-generating-count"
                    status={state.running >= state.limit.limit ? "warning" : "info"}
                    size="sm"
                    leadingIcon={<LoadingIcon className="motion-safe:animate-spin" />}
                  >
                    {t("chat.generatingCount", { running: state.running, limit: state.limit.limit })}
                  </Badge>
                )}
                <Button type="button" variant="primary" size="sm" leadingIcon={SendIcon} disabled={!modelsAvailable || (!prompt.trim() && !attachments.length)} onClick={submit}>
                  {t("chat.send")}
                </Button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </HtmlPreviewProvider>
  );
}

function FilePicker({ accept, title, icon, onFiles, disabled, disabledReason }: {
  disabled: boolean;
  disabledReason?: string;
  accept: string;
  title: string;
  icon: React.ReactNode;
  onFiles: (files: FileList | null) => void;
}) {
  const ref = useRef<HTMLInputElement>(null);
  return <>
    <input ref={ref} className="playground-hidden-input" type="file" disabled={disabled} accept={accept} multiple onChange={(event) => { onFiles(event.target.files); event.target.value = ""; }} />
    {disabled ? (
      <Tooltip content={disabledReason ?? title}>
        <span tabIndex={0} role="group" aria-label={disabledReason} className="inline-flex">
          <Button type="button" variant="ghost" size="sm" iconOnly disabled aria-label={title}>
            {icon}
          </Button>
        </span>
      </Tooltip>
    ) : (
      <Tooltip content={title}>
        <Button type="button" variant="ghost" size="sm" iconOnly onClick={() => ref.current?.click()} aria-label={title}>
          {icon}
        </Button>
      </Tooltip>
    )}
  </>;
}

function readDataURL(file: File, errorMessage: string): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(new Error(errorMessage));
    reader.readAsDataURL(file);
  });
}
