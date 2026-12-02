import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { APIError } from "../../../apiError";
import { Button } from "../../../components/ui/button";
import { Container, ContainerBody, ContainerHeader } from "../../../components/ui/container";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../../components/ui/select";
import { confirm, message } from "../../../ui-kit/feedback";
import { Notice } from "../../../ui-kit/Notice";
import { Spinner } from "../../../ui-kit/Spinner";
import { consoleMenuApi, type MenuEditor } from "../../../consoleMenuApi";
import { loadConsoleManifest } from "../../../extensions/featureAccess";
import { menuLabel } from "../../../app/menu/consoleMenu";
import { formatTime } from "../../../i18n/datetime";
import MenuTree, { type FieldError } from "./MenuTree";
import MenuPreview from "./MenuPreview";
import { GroupDialog, ItemDialog } from "./MenuEntryDialogs";
import {
  addGroup, addItem, customID, customItem, draftOf, findItem, removeGroup, removeItem, replay, sameSave, toSave, updateGroup, updateItem,
  type CustomItemFields, type Edit, type MenuDraft,
} from "./menuDraft";
import { useUnsavedChangesGuard } from "./useUnsavedChangesGuard";

export const MENU_ANCHOR = "menu";

type Dialog =
  | { kind: "group"; id?: string }
  | { kind: "item"; id?: string; group?: string };

const CONFLICT = "MENU_REVISION_CONFLICT";

/** refusalOf is a save's refusal as the editor shows it: at the entry it names, else above the tree. */
function refusalOf(error: unknown): FieldError | { text: string } {
  const text = error instanceof Error ? error.message : String(error);
  if (error instanceof APIError && typeof error.params?.id === "string") {
    return { id: error.params.id, field: typeof error.params.field === "string" ? error.params.field : undefined, text };
  }
  return { text };
}

/**
 * MenuSettings is menu management (Settings > Menu, administrators only):
 * the console's side menu as a tree to reorder, move, hide, rename and add
 * to, with each role's resulting menu beside it. A save sends only what
 * differs from the default; the server checks it, keeps it as overrides and
 * refuses a save based on a menu someone else changed since (409).
 */
export default function MenuSettings() {

  const { t, i18n } = useTranslation("menu");
  const { t: tc } = useTranslation("common");
  const language = i18n.resolvedLanguage ?? i18n.language ?? "en";
  const [editor, setEditor] = useState<MenuEditor>();
  const [draft, setDraft] = useState<MenuDraft>();
  const [loadError, setLoadError] = useState<string>();
  const [saving, setSaving] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [error, setError] = useState<FieldError | { text: string }>();
  const [dialog, setDialog] = useState<Dialog>();
  const root = useRef<HTMLDivElement>(null);
  // The edits since the editor last took the server's menu: replayed on
  // another administrator's menu after a conflict.
  const edits = useRef<Edit[]>([]);

  const load = useCallback(() => {
    setLoadError(undefined);
    return consoleMenuApi.editor().then(
      (answer) => { edits.current = []; setEditor(answer); setDraft(draftOf(answer)); setConflict(false); setError(undefined); return answer; },
      (e: unknown) => { setLoadError(e instanceof Error ? e.message : String(e)); return undefined; },
    );
  }, []);
  useEffect(() => { void load(); }, [load]);

  const save = useMemo(() => (draft && editor ? toSave(draft, editor) : undefined), [draft, editor]);
  const saved = useMemo(() => (editor ? toSave(draftOf(editor), editor) : undefined), [editor]);
  const dirty = Boolean(save && saved && !sameSave(save, saved));
  useUnsavedChangesGuard(dirty, root, () => new Promise((resolve) => {
    confirm({ title: t("guard.title"), content: <p>{t("guard.body")}</p>, okText: t("guard.leave"), okButtonProps: { danger: true }, onOk: () => resolve(true), onCancel: () => resolve(false) });
  }));

  const edit = (change: Edit) => {
    edits.current = [...edits.current, change];
    setDraft((current) => (current ? change(current) : current));
    setError(undefined);
  };
  const discard = () => {
    if (!editor) return;
    edits.current = [];
    setDraft(draftOf(editor));
    setError(undefined);
  };
  const settled = (answer: MenuEditor, done: string) => {
    edits.current = [];
    setEditor(answer);
    setDraft(draftOf(answer));
    setConflict(false);
    setError(undefined);
    message.success(done);
    // The side menu follows at once.
    void loadConsoleManifest();
  };
  const refused = (e: unknown) => {
    if (e instanceof APIError && e.code === CONFLICT) setConflict(true);
    else setError(refusalOf(e));
  };
  const submit = async () => {
    if (!save) return;
    setSaving(true);
    try {
      settled(await consoleMenuApi.save(save), t("editor.saved"));
    } catch (e) {
      refused(e);
    } finally {
      setSaving(false);
    }
  };
  const resetAll = () => {
    if (!editor) return;
    confirm({
      title: t("editor.resetAllTitle"),
      content: <p>{t("editor.resetAllBody")}</p>,
      okText: t("editor.resetAll"),
      okButtonProps: { danger: true },
      onOk: async () => {
        try {
          settled(await consoleMenuApi.reset(editor.revision), t("editor.resetDone"));
        } catch (e) {
          refused(e);
        }
      },
    });
  };
  // After a conflict: take the other administrator's menu as the base and
  // keep these edits on top of it, or drop them.
  const reapply = async () => {
    const mine = edits.current;
    const fresh = await load();
    if (!fresh) return;
    edits.current = mine;
    setDraft(replay(draftOf(fresh), mine));
  };

  // A dialog's entry is checked by the server before it joins the draft.
  const check = async (next: MenuDraft, id: string) => {
    if (!editor) return undefined;
    try {
      await consoleMenuApi.preview(toSave(next, editor));
      return undefined;
    } catch (e) {
      const refusal = refusalOf(e);
      return "id" in refusal && refusal.id !== id ? { text: refusal.text } : { field: "field" in refusal ? refusal.field : undefined, text: refusal.text };
    }
  };

  if (loadError) return <Notice tone="danger" title={loadError} action={<Button variant="secondary" size="sm" onClick={() => void load()}>{t("editor.retry")}</Button>} />;
  if (!editor || !draft || !save) return <Spinner label={t("editor.loading")} />;

  const groupName = (id: string) => {
    const group = draft.groups.find((g) => g.id === id);
    return group ? menuLabel(tc, language, { labelKey: group.label_key, label: group.label }) || t("editor.overviewGroup") : id;
  };
  const pages = draft.groups.flatMap((group) => group.items.filter((item) => item.target.kind === "internal" && !item.hidden));
  const editingItem = dialog?.kind === "item" && dialog.id ? findItem(draft, dialog.id)?.item : undefined;
  const editingGroup = dialog?.kind === "group" && dialog.id ? draft.groups.find((g) => g.id === dialog.id) : undefined;

  return (
    <div ref={root} id={MENU_ANCHOR} className="flex flex-col gap-4">
      <Container>
        <ContainerHeader>
          <span className="flex min-w-0 flex-col">
            <span className="font-semibold">{t("editor.title")}</span>
            <span className="text-label text-fg-muted">
              {editor.updated_by && editor.updated_at
                ? t("editor.lastSaved", { by: editor.updated_by, at: formatTime(editor.updated_at) })
                : t("editor.neverSaved")}
            </span>
          </span>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" onClick={() => setDialog({ kind: "group" })}>{t("editor.addGroup")}</Button>
            <Button variant="secondary" onClick={() => setDialog({ kind: "item" })}>{t("editor.addItem")}</Button>
          </div>
        </ContainerHeader>
        <ContainerBody className="flex flex-col gap-4">
          <p className="text-fg-muted">{t("editor.intro")}</p>
          {conflict && (
            <Notice tone="warning" role="alert" title={t("conflict.title")} action={
              <div className="flex flex-wrap gap-2">
                <Button variant="primary" size="sm" onClick={() => void reapply()}>{t("conflict.reapply")}</Button>
                <Button variant="secondary" size="sm" onClick={() => void load()}>{t("conflict.discard")}</Button>
              </div>
            }>{t("conflict.body")}</Notice>
          )}
          {error && !("id" in error) && <Notice tone="danger" role="alert" title={error.text} />}
          <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_280px]">
            <MenuTree
              draft={draft}
              editor={editor}
              error={error && "id" in error ? error : undefined}
              onChange={edit}
              onEditItem={(id) => setDialog({ kind: "item", id })}
              onDeleteItem={(id) => edit((d) => removeItem(d, id))}
              onEditGroup={(id) => setDialog({ kind: "group", id })}
              onDeleteGroup={(id) => edit((d) => removeGroup(d, id))}
            />
            <div className="flex flex-col gap-4">
              <label className="flex flex-col gap-1">
                <span>{t("editor.landing")}</span>
                <Select value={draft.landing || editor.default_landing} onValueChange={(id) => edit((d) => ({ ...d, landing: id === editor.default_landing ? "" : id }))}>
                  <SelectTrigger aria-label={t("editor.landing")} className="w-full" />
                  <SelectContent>
                    {pages.map((item) => <SelectItem key={item.id} value={item.id}>{menuLabel(tc, language, { labelKey: item.label_key, label: item.label })}</SelectItem>)}
                  </SelectContent>
                </Select>
                <span className="text-label text-fg-muted">{t("editor.landingHint")}</span>
              </label>
              <MenuPreview save={save} roles={editor.roles} onRefused={(e) => setError(refusalOf(e))} />
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border-subtle pt-3">
            {dirty && <span className="me-auto text-label text-fg-warning" role="status">{t("editor.unsaved")}</span>}
            <Button variant="ghost" tone="warning" onClick={resetAll}>{t("editor.resetAll")}</Button>
            <Button variant="secondary" disabled={!dirty || saving} onClick={discard}>{t("editor.discard")}</Button>
            <Button variant="primary" disabled={!dirty} loading={saving} onClick={() => void submit()}>{t("editor.save")}</Button>
          </div>
        </ContainerBody>
      </Container>

      <GroupDialog
        open={dialog?.kind === "group"}
        initial={editingGroup?.label}
        onClose={() => setDialog(undefined)}
        check={(label) => {
          const id = editingGroup?.id ?? customID();
          return check(editingGroup ? updateGroup(draft, id, { label }) : addGroup(draft, label, id), id);
        }}
        onDone={(label) => {
          const id = editingGroup?.id ?? customID();
          edit((d) => (editingGroup ? updateGroup(d, id, { label }) : addGroup(d, label, id)));
          setDialog(undefined);
        }}
      />
      <ItemDialog
        open={dialog?.kind === "item"}
        initial={editingItem ? { label: editingItem.label, icon: editingItem.icon, target: editingItem.target } : undefined}
        icons={editor.icons}
        groups={draft.groups.map((g) => ({ id: g.id, name: groupName(g.id) }))}
        group={dialog?.kind === "item" ? dialog.group : undefined}
        onClose={() => setDialog(undefined)}
        check={(fields, group) => {
          const id = editingItem?.id ?? customID();
          return check(withItem(draft, editor, fields, group, id, Boolean(editingItem)), id);
        }}
        onDone={(fields, group) => {
          const id = editingItem?.id ?? customID();
          const existing = Boolean(editingItem);
          edit((d) => withItem(d, editor, fields, group, id, existing));
          setDialog(undefined);
        }}
      />
    </div>
  );
}

/** withItem is the draft with a custom item added to group, or (existing) changed. */
function withItem(draft: MenuDraft, editor: MenuEditor, fields: CustomItemFields, group: string, id: string, existing: boolean): MenuDraft {
  if (existing) return updateItem(draft, id, { label: fields.label, icon: fields.icon, target: fields.target });
  return addItem(draft, group, customItem(fields, editor.roles, id));
}
