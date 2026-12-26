import Loading01Icon from "@hugeicons/core-free-icons/Loading01Icon";
import PanelLeftCloseIcon from "@hugeicons/core-free-icons/PanelLeftCloseIcon";
import PanelLeftOpenIcon from "@hugeicons/core-free-icons/PanelLeftOpenIcon";
import { useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "../../components/ui/dropdown";
import { Input } from "../../components/ui/input";
import { MenuItem } from "../../components/ui/menu-item";
import { Tooltip } from "../../components/ui/tooltip";
import { createHugeIcon } from "../../lib/huge-icon";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { confirm } from "../../ui-kit/feedback";
import { MAX_CONVERSATIONS, streamingMessages, type Conversation } from "./conversations/model";
import type { ConversationStore } from "./conversations/store";
import type { PlaygroundModel } from "./types";

const LoadingIcon = createHugeIcon(Loading01Icon);
const CollapseIcon = createHugeIcon(PanelLeftCloseIcon);
const ExpandIcon = createHugeIcon(PanelLeftOpenIcon);

const DAY_MS = 24 * 60 * 60 * 1000;

function dayGroup(updatedAt: number, now: Date): "today" | "yesterday" | "earlier" {
  const midnight = new Date(now.getFullYear(), now.getMonth(), now.getDate()).getTime();
  if (updatedAt >= midnight) return "today";
  if (updatedAt >= midnight - DAY_MS) return "yesterday";
  return "earlier";
}

export default function ConversationSidebar({
  store,
  conversations,
  currentID,
  persistent,
  models,
  collapsed,
  onCollapse,
}: {
  store: ConversationStore;
  conversations: Conversation[];
  currentID?: string;
  persistent: boolean;
  models: PlaygroundModel[];
  collapsed: boolean;
  onCollapse: (collapsed: boolean) => void;
}) {
  const { t } = useTranslation("playground");
  const [renaming, setRenaming] = useState<{ id: string; title: string }>();
  const skipBlurCommitRef = useRef(false);
  const suppressReturnFocusRef = useRef(false);
  const generating = conversations.filter((conversation) => streamingMessages(conversation).length).length;
  const labelOf = (id: string) => models.find((model) => model.id === id)?.label || id;
  const titleOf = (conversation: Conversation) => conversation.title || t("conversations.untitled");
  const subtitle = (conversation: Conversation) => conversation.mode === "compare"
    ? t("conversations.compareColumns", { count: conversation.columns.length })
    : labelOf(conversation.columns[0]?.model ?? "");
  const startRename = (conversation: Conversation) => {
    skipBlurCommitRef.current = false;
    suppressReturnFocusRef.current = true;
    setRenaming({ id: conversation.id, title: conversation.title });
  };
  const cancelRename = () => {
    skipBlurCommitRef.current = true;
    setRenaming(undefined);
  };
  const commitRename = () => {
    if (renaming) store.rename(renaming.id, renaming.title);
    setRenaming(undefined);
  };
  const confirmDelete = (conversation: Conversation) => {
    suppressReturnFocusRef.current = true;
    confirm({
      title: t("conversations.deleteTitle"),
      content: t("conversations.deleteContent", { title: titleOf(conversation) }),
      okText: t("conversations.delete"),
      okButtonProps: { danger: true },
      cancelText: t("conversations.cancel"),
      onOk: () => store.remove(conversation.id),
    });
  };
  const resolveMenuFinalFocus = () => {
    if (suppressReturnFocusRef.current) {
      suppressReturnFocusRef.current = false;
      return false;
    }
    return true;
  };

  if (collapsed) {
    return (
      <aside className="playground-conversations is-collapsed" aria-label={t("conversations.list")}>
        <Tooltip content={t("conversations.new")} side="right">
          <Button type="button" variant="ghost" size="md" iconOnly onClick={() => store.newConversation()} aria-label={t("conversations.new")}>
            <ConsoleIcon.add />
          </Button>
        </Tooltip>
        <Tooltip content={t("conversations.expand")} side="right">
          <Button type="button" variant="ghost" size="md" iconOnly onClick={() => onCollapse(false)} aria-label={t("conversations.expand")}>
            <ExpandIcon />
          </Button>
        </Tooltip>
        {!!generating && (
          <span className="playground-conversations-badge" title={t("conversations.generatingCount", { count: generating })}>
            <LoadingIcon className="motion-safe:animate-spin" size={14} aria-hidden="true" /> {generating}
          </span>
        )}
      </aside>
    );
  }

  const now = new Date();
  const groups = (["today", "yesterday", "earlier"] as const)
    .map((group) => ({ group, items: conversations.filter((conversation) => dayGroup(conversation.updatedAt, now) === group) }))
    .filter(({ items }) => items.length);
  return (
    <aside className="playground-conversations" aria-label={t("conversations.list")}>
      <div className="playground-conversations-head">
        <Button type="button" variant="primary" size="md" className="flex-1" leadingIcon={ConsoleIcon.add} onClick={() => store.newConversation()}>
          {t("conversations.new")}
        </Button>
        <Tooltip content={t("conversations.collapse")}>
          <Button type="button" variant="ghost" size="md" iconOnly onClick={() => onCollapse(true)} aria-label={t("conversations.collapse")}>
            <CollapseIcon />
          </Button>
        </Tooltip>
      </div>
      <div className="playground-conversations-list">
        {groups.map(({ group, items }) => (
          <section key={group} aria-label={t(`conversations.${group}`)}>
            <div className="playground-conversations-group">{t(`conversations.${group}`)}</div>
            {items.map((conversation) => {
              const selected = conversation.id === currentID;
              const busy = streamingMessages(conversation).length > 0;
              if (renaming?.id === conversation.id) {
                return (
                  <div key={conversation.id} className="playground-conversation is-selected">
                    <Input
                      size="sm"
                      autoFocus
                      className="mx-1.5 my-1"
                      aria-label={t("conversations.titleAria")}
                      value={renaming.title}
                      maxLength={80}
                      onChange={(event) => setRenaming({ id: conversation.id, title: event.target.value })}
                      onBlur={() => {
                        if (skipBlurCommitRef.current) {
                          skipBlurCommitRef.current = false;
                          return;
                        }
                        commitRename();
                      }}
                      onKeyDown={(event) => {
                        if (event.nativeEvent.isComposing || event.keyCode === 229) return;
                        if (event.key === "Enter") {
                          event.preventDefault();
                          skipBlurCommitRef.current = true;
                          commitRename();
                        } else if (event.key === "Escape") {
                          event.preventDefault();
                          cancelRename();
                        }
                      }}
                    />
                  </div>
                );
              }
              return (
                <div key={conversation.id} className={`playground-conversation${selected ? " is-selected" : ""}`}>
                  <button type="button" className="playground-conversation-open" aria-current={selected ? "true" : undefined} onClick={() => store.open(conversation.id)}>
                    <span className="playground-conversation-title">{titleOf(conversation)}</span>
                    <span className="playground-conversation-subtitle">{subtitle(conversation)}</span>
                  </button>
                  {busy && (
                    <Tooltip content={t("conversations.generating")}>
                      <span className="playground-conversation-busy inline-flex" role="status" aria-label={t("conversations.generating")}>
                        <LoadingIcon className="motion-safe:animate-spin" size={14} aria-hidden="true" />
                      </span>
                    </Tooltip>
                  )}
                  <DropdownMenu onOpenChange={(open) => { if (open) suppressReturnFocusRef.current = false; }}>
                    <DropdownTrigger
                      render={
                        <Button
                          type="button"
                          variant="ghost"
                          size="sm"
                          iconOnly
                          className="playground-conversation-more data-[popup-open]:opacity-100! aria-expanded:opacity-100!"
                          aria-label={t("conversations.more", { title: titleOf(conversation) })}
                        >
                          <ConsoleIcon.more />
                        </Button>
                      }
                    />
                    <DropdownContent align="end" finalFocus={resolveMenuFinalFocus}>
                      <MenuItem
                        icon={ConsoleIcon.edit}
                        label={t("conversations.rename")}
                        onSelect={() => startRename(conversation)}
                      />
                      <MenuItem
                        icon={ConsoleIcon.delete}
                        label={t("conversations.delete")}
                        className="text-fg-danger [&_*]:text-fg-danger"
                        onSelect={() => confirmDelete(conversation)}
                      />
                    </DropdownContent>
                  </DropdownMenu>
                </div>
              );
            })}
          </section>
        ))}
      </div>
      <span className="playground-conversations-foot text-fg-muted">
        {persistent ? t("conversations.storedHere", { count: MAX_CONVERSATIONS }) : t("conversations.notStored")}
      </span>
    </aside>
  );
}
