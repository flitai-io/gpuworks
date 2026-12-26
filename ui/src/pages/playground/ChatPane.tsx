import CodeIcon from "@hugeicons/core-free-icons/CodeIcon";
import Eraser01Icon from "@hugeicons/core-free-icons/Eraser01Icon";
import PauseCircleIcon from "@hugeicons/core-free-icons/PauseCircleIcon";
import SlidersHorizontalIcon from "@hugeicons/core-free-icons/SlidersHorizontalIcon";
import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api as platformAPI } from "../../api";
import EmptyState from "../../components/EmptyState";
import { Button } from "../../components/ui/button";
import {
  Combobox,
  ComboboxContent,
  ComboboxEmpty,
  ComboboxInput,
  ComboboxItem,
  ComboboxList,
  ComboboxTrigger,
} from "../../components/ui/combobox";
import { Tooltip } from "../../components/ui/tooltip";
import { useFollowScroll } from "../../hooks/useFollowScroll";
import { createHugeIcon } from "../../lib/huge-icon";
import { keepChoiceOnEscape, selectOnTab } from "../../ui-kit/comboboxKeys";
import { message } from "../../ui-kit/feedback";
import { modelSwitchParameters } from "./catalogParameters";
import { historyMessages, prepareColumnChat } from "./conversations/history";
import type { ConversationColumn } from "./conversations/model";
import type { ConversationStore } from "./conversations/store";
import MessageBubble from "./MessageBubble";
import ParametersPanel from "./ParametersPanel";
import { knownClass, type PlaygroundPriorityClasses } from "./priorityClasses";
import SleepNotice from "./SleepNotice";
import type {
  ChatMessage,
  ParameterDefinition,
  PlaygroundModel,
  StreamOptionDefinition,
} from "./types";
import UnsupportedModel from "./UnsupportedModel";
import ViewCodeModal from "./ViewCodeModal";

const ParametersIcon = createHugeIcon(SlidersHorizontalIcon);
const CodeButtonIcon = createHugeIcon(CodeIcon);
const ClearIcon = createHugeIcon(Eraser01Icon);
const StopIcon = createHugeIcon(PauseCircleIcon);

interface ModelOption {
  value: string;
  label: string;
  disabled?: boolean;
}

interface ChatPaneProps {
  store: ConversationStore;
  column: ConversationColumn;
  models: PlaygroundModel[];
  definitions: ParameterDefinition[];
  streamOptions: StreamOptionDefinition[];
  /** The column number in a compare conversation. */
  number?: number;
  onCatalogChanged?: () => void;
  /** Keep the message list pinned to the newest reply. */
  follow: boolean;
  /** The user scrolled away from the newest reply. */
  onScrollAway: () => void;
  /** The request priority classes a reply may ask for. */
  priorityClasses: PlaygroundPriorityClasses;
}

type Entry = { kind: "message"; message: ChatMessage } | { kind: "switch"; key: string; model: string };

/**
 * entries interleaves the history with a marker wherever the column's model
 * changed: before the question the new model answered first, and at the end
 * when the model was switched after the last reply.
 */
function entries(column: ConversationColumn): Entry[] {
  const out: Entry[] = [];
  let lastModel: string | undefined;
  column.messages.forEach((message, index) => {
    const reply = message.role === "user" ? column.messages[index + 1] : undefined;
    if (reply?.model && lastModel && reply.model !== lastModel) out.push({ kind: "switch", key: `switch-${message.id}`, model: reply.model });
    if (message.role === "assistant" && message.model) lastModel = message.model;
    out.push({ kind: "message", message });
  });
  if (lastModel && column.model && column.model !== lastModel) out.push({ kind: "switch", key: "switch-pending", model: column.model });
  return out;
}

// Memoized: a reply streaming in one column leaves the other columns alone.
const ChatPane = memo(function ChatPane({
  store,
  column,
  models,
  definitions,
  streamOptions,
  number,
  onCatalogChanged,
  follow,
  onScrollAway,
  priorityClasses,
}: ChatPaneProps) {
  const { t } = useTranslation("playground");
  const { t: tCommon } = useTranslation("common");
  const chatModels = useMemo(() => models.filter((model) => model.operations.some((operation) => operation.type === "openai.chat")), [models]);
  const switchParameters = useMemo(() => modelSwitchParameters(models, definitions, streamOptions), [models, definitions, streamOptions]);
  const [showParameters, setShowParameters] = useState(false);
  const [modelOpen, setModelOpen] = useState(false);
  const [modelQuery, setModelQuery] = useState("");
  // A class saved with the conversation that no longer exists falls back to
  // the default, or every reply would be refused.
  const chosenClass = column.parameters.priorityClass;
  const keptClass = knownClass(chosenClass, priorityClasses);
  useEffect(() => {
    if (keptClass !== chosenClass) store.setParameters(column.id, { ...column.parameters, priorityClass: keptClass });
  }, [keptClass, chosenClass, store, column.id, column.parameters]);
  const [codeOpen, setCodeOpen] = useState(false);
  const [waking, setWaking] = useState(false);
  const viewportRef = useRef<HTMLDivElement>(null);
  const messages = column.messages;
  useFollowScroll(viewportRef, follow, onScrollAway, messages);

  const selectedModel = chatModels.find((model) => model.id === column.model);
  const unavailableLabel = column.model && !selectedModel
    ? t(models.some((model) => model.id === column.model) ? "pane.unsupportedSelection" : "pane.unavailableSelection", { model: column.model })
    : undefined;
  const modelOptions = useMemo<ModelOption[]>(() => [
    ...(unavailableLabel ? [{ value: column.model, label: unavailableLabel, disabled: true }] : []),
    ...chatModels.map((model) => ({ value: model.id, label: model.label })),
  ], [unavailableLabel, column.model, chatModels]);
  const selectedOption = modelOptions.find((option) => option.value === column.model) ?? null;
  const modelAriaLabel = number ? t("pane.columnModel", { number }) : t("pane.model");
  const codeBody = useMemo(() => {
    try {
      return prepareColumnChat(column, streamOptions, selectedModel?.operations.find((op) => op.type === "openai.chat")).body;
    } catch {
      return { model: column.model, messages: historyMessages(column), stream: true };
    }
  }, [column, selectedModel, streamOptions]);
  const wake = async () => {
    if (!selectedModel?.deployment_id) return;
    setWaking(true);
    try {
      await platformAPI.wakeDeployment(selectedModel.deployment_id);
      message.success(t("pane.wakeSubmitted"));
      onCatalogChanged?.();
    } catch (error) {
      message.error((error as Error).message);
    } finally {
      setWaking(false);
    }
  };

  return (
    <section className="playground-chat-pane">
      <header className="playground-pane-toolbar">
        {number && <span className="playground-column-number">{number}</span>}
        <Combobox
          autoHighlight
          open={modelOpen}
          items={modelOptions}
          value={selectedOption}
          inputValue={modelQuery}
          onInputValueChange={setModelQuery}
          onOpenChange={(open) => { setModelOpen(open); if (!open) setModelQuery(""); }}
          isItemEqualToValue={(a, b) => a.value === b.value}
          itemToStringLabel={(option) => option.label}
          filter={(option, query) => option.label.toLowerCase().includes(query.trim().toLowerCase())}
          onValueChange={(option) => {
            if (option && !option.disabled && option.value !== column.model) store.setModel(column.id, option.value, switchParameters);
          }}
        >
          <ComboboxTrigger
            className="playground-model-select min-w-0 flex-1 bg-surface-floating"
            aria-label={modelAriaLabel}
            title={selectedOption?.label}
            onKeyDownCapture={(event) => {
              if (modelOpen || event.key.length !== 1 || event.key === " " || event.altKey || event.ctrlKey || event.metaKey || event.nativeEvent.isComposing) return;
              event.stopPropagation();
              event.preventDefault();
              setModelQuery(event.key);
              setModelOpen(true);
            }}
          >
            {selectedOption ? selectedOption.label : <span className="text-fg-subtle">{t("pane.modelPlaceholder")}</span>}
          </ComboboxTrigger>
          <ComboboxContent className="max-w-[92vw]">
            <ComboboxInput
              className="mb-1"
              onKeyDown={(event) => {
                if (event.key === "Tab") return selectOnTab(event);
                keepChoiceOnEscape(event);
                if (event.key === "Enter" && (event.nativeEvent.isComposing || event.keyCode === 229)) {
                  event.preventDefault();
                  event.preventBaseUIHandler();
                }
              }}
              aria-label={tCommon("resourceTable.searchOptions")}
              placeholder={t("pane.modelPlaceholder")}
              showTrigger={false}
            />
            <ComboboxEmpty>{chatModels.length ? t("deployments:detailLayout.noMatches") : t("pane.noModels")}</ComboboxEmpty>
            <ComboboxList>
              {(option: ModelOption) => (
                <ComboboxItem key={option.value} value={option} title={option.label} disabled={option.disabled}>
                  {option.label}
                </ComboboxItem>
              )}
            </ComboboxList>
          </ComboboxContent>
        </Combobox>
        <div className="flex shrink-0 items-center gap-0.5">
          <Tooltip content={t("pane.parameters")}>
            <Button
              type="button"
              variant={showParameters ? "primary" : "ghost"}
              size="sm"
              iconOnly
              aria-pressed={showParameters}
              onClick={() => setShowParameters((value) => !value)}
              aria-label={t("pane.parameters")}
            >
              <ParametersIcon />
            </Button>
          </Tooltip>
          <Tooltip content={t("pane.viewCode")}>
            {selectedModel ? (
              <Button
                type="button"
                variant="ghost"
                size="sm"
                iconOnly
                onClick={() => setCodeOpen(true)}
                aria-label={t("pane.viewCode")}
              >
                <CodeButtonIcon />
              </Button>
            ) : (
              <span tabIndex={0} className="inline-flex">
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  iconOnly
                  disabled
                  aria-label={t("pane.viewCode")}
                >
                  <CodeButtonIcon />
                </Button>
              </span>
            )}
          </Tooltip>
          <Tooltip content={t("pane.clear")}>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              iconOnly
              onClick={() => store.clear(column.id)}
              aria-label={t("pane.clear")}
            >
              <ClearIcon />
            </Button>
          </Tooltip>
        </div>
      </header>
      <SleepNotice
        className="playground-sleep-alert"
        model={selectedModel}
        action={(
          <Button type="button" variant="secondary" size="sm" loading={waking} onClick={wake}>
            {t("pane.wake")}
          </Button>
        )}
      />
      <div className={`playground-pane-body${showParameters ? " has-parameters" : ""}`}>
        <div className="playground-message-list" ref={viewportRef}>
          {!messages.length && (
            <div className="mt-24">
              <EmptyState compact description={chatModels.length ? t("pane.start") : t("pane.noModels")} />
            </div>
          )}
          {entries(column).map((entry) => entry.kind === "message"
            ? <MessageBubble key={entry.message.id} message={entry.message} />
            : <div key={entry.key} className="playground-model-switch" role="separator"><span>{t("pane.modelSwitched", { model: entry.model })}</span></div>)}
        </div>
        {showParameters && (
          <aside className="playground-parameter-aside">
            {number && (
              <Button
                type="button"
                variant="secondary"
                size="sm"
                className="w-full"
                onClick={() => { store.applyParameters(column.id); message.success(t("chat.appliedAll")); }}
              >
                {t("pane.applyAll")}
              </Button>
            )}
            <ParametersPanel
              definitions={definitions}
              presets={selectedModel?.extra_parameter_presets ?? []}
              streamOptions={streamOptions}
              value={column.parameters}
              onChange={(value) => store.setParameters(column.id, value)}
              priority={selectedModel?.request_priority ? { classes: priorityClasses.classes, scheduling: !!selectedModel.priority_scheduling } : undefined}
            />
          </aside>
        )}
      </div>
      {store.generating(column) && (
        <Button
          type="button"
          variant="tertiary"
          className="playground-stop-button absolute"
          leadingIcon={StopIcon}
          onClick={() => store.stop(column.id)}
        >
          {t("pane.stop")}
        </Button>
      )}
      {column.model && !selectedModel && <UnsupportedModel modelID={column.model} models={models} />}
      {selectedModel && <ViewCodeModal open={codeOpen} onClose={() => setCodeOpen(false)} body={codeBody} model={selectedModel} />}
    </section>
  );
});

export default ChatPane;
