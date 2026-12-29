import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type Model } from "../../api";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { Tooltip } from "../../components/ui/tooltip";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { message } from "../../ui-kit/feedback";

/**
 * The model's source id, editable in place when the server says it may be
 * changed (a local or URL model). Enter and leaving the field save, Escape cancels.
 */
export default function ModelSourceIDField({
  model,
  editable,
  onChanged,
}: {
  model: Model;
  editable: boolean;
  onChanged: (model: Model) => void;
}) {
  const { t } = useTranslation("models");
  const [saving, setSaving] = useState(false);
  // What is being typed; null while the id is only shown.
  const [draft, setDraft] = useState<string | null>(null);
  const editButton = useRef<HTMLButtonElement>(null);
  const refocus = useRef(false);
  // Closing the field takes the focus from it, which must not close it a second time.
  const editing = useRef(false);
  useEffect(() => {
    if (draft !== null || saving || !refocus.current) return;
    refocus.current = false;
    editButton.current?.focus();
  }, [draft, saving]);
  const save = async (value: string) => {
    const next = value.trim();
    if (!next || next === model.source_id || saving) return;
    setSaving(true);
    try {
      const updated = await api.updateModelSourceID(model.id, next);
      message.success(t("detail.message.sourceIDUpdated"));
      onChanged(updated);
    } catch (e) {
      message.error(t("detail.message.sourceIDFailed", { detail: (e as Error).message }));
    } finally {
      setSaving(false);
    }
  };
  if (!editable || !model.source_id_editable) return <>{model.source_id}</>;
  const finish = (keep: boolean) => {
    if (draft === null || !editing.current) return;
    editing.current = false;
    setDraft(null);
    if (keep) void save(draft);
  };
  return (
    <>
      {draft === null
        ? <span className="inline-flex max-w-full items-center gap-1">
          <span className="min-w-0 [overflow-wrap:anywhere]">{model.source_id}</span>
          <Tooltip content={t("detail.editSourceID")}>
            <Button ref={editButton} variant="ghost" size="xs" iconOnly loading={saving} disabled={saving} aria-label={t("detail.editSourceID")} onClick={() => { editing.current = true; setDraft(model.source_id); }}><ConsoleIcon.edit aria-hidden /></Button>
          </Tooltip>
        </span>
        : <Input autoFocus aria-label={t("column.sourceID")} maxLength={255} value={draft}
          onChange={(event) => setDraft(event.target.value)}
          onBlur={() => finish(true)}
          onKeyDown={(event) => {
            // An input method's Enter and Escape end its word, not the edit.
            if (event.nativeEvent.isComposing || event.keyCode === 229 || (event.key !== "Enter" && event.key !== "Escape")) return;
            // The dialog around the field stays open.
            event.preventDefault();
            event.stopPropagation();
            if (event.shiftKey || event.ctrlKey || event.altKey || event.metaKey) return;
            refocus.current = true;
            finish(event.key === "Enter");
          }} />}
      <span className="block text-label text-fg-muted">{t("detail.editSourceIDHint")}</span>
    </>
  );
}
