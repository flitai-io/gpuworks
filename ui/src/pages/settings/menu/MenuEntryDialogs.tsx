import { createElement, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../../components/ui/dialog";
import { Input } from "../../../components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../../components/ui/select";
import { Segmented } from "../../../ui-kit/Segmented";
import { Notice } from "../../../ui-kit/Notice";
import type { MenuText } from "../../../consoleManifest";
import { menuIcon } from "../../../app/menu/menuIcons";
import type { CustomItemFields } from "./menuDraft";

/**
 * Check asks the server whether the menu with this entry would save: it
 * resolves to nothing when it would, or to the refusal (the field at fault and
 * its text) when not. The dialogs judge nothing themselves.
 */
export type Check = () => Promise<{ field?: string; text: string } | undefined>;

function NameFields({ label, onChange, invalid }: { label: MenuText; onChange: (label: MenuText) => void; invalid?: string }) {
  const { t } = useTranslation("menu");
  return (
    <div className="flex flex-wrap gap-3">
      <label className="flex min-w-40 flex-1 flex-col gap-1">
        <span>{t("editor.nameEn")}</span>
        <Input aria-label={t("editor.nameEn")} value={label.en} aria-invalid={invalid === "label.en" || invalid === "label" || undefined}
          onChange={(event) => onChange({ ...label, en: event.target.value })} />
      </label>
      <label className="flex min-w-40 flex-1 flex-col gap-1">
        <span>{t("editor.nameZh")}</span>
        <Input aria-label={t("editor.nameZh")} value={label.zh} aria-invalid={invalid === "label.zh" || invalid === "label" || undefined}
          onChange={(event) => onChange({ ...label, zh: event.target.value })} />
      </label>
    </div>
  );
}

/** GroupDialog names a new custom group, or renames one. */
export function GroupDialog({ open, initial, onClose, onDone, check }: {
  open: boolean;
  initial?: MenuText;
  onClose: () => void;
  onDone: (label: MenuText) => void;
  check: (label: MenuText) => ReturnType<Check>;
}) {
  const { t } = useTranslation("menu");
  const { t: tc } = useTranslation("common");
  const [label, setLabel] = useState<MenuText>({ en: "", zh: "" });
  const [error, setError] = useState<{ field?: string; text: string }>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (open) { setLabel(initial ?? { en: "", zh: "" }); setError(undefined); }
    // Filled once per opening, like the entry dialog.
  }, [open]);
  const submit = async () => {
    setBusy(true);
    try {
      const refusal = await check({ en: label.en.trim(), zh: label.zh.trim() });
      if (refusal) setError(refusal);
      else onDone({ en: label.en.trim(), zh: label.zh.trim() });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tc("actions.close")}>
        <DialogHeader><DialogTitle>{initial ? t("dialog.editGroupTitle") : t("dialog.addGroupTitle")}</DialogTitle></DialogHeader>
        <div className="flex flex-col gap-3">
          <NameFields label={label} onChange={setLabel} invalid={error?.field} />
          {error && <Notice tone="danger" role="alert" title={error.text} />}
        </div>
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>{tc("actions.cancel")}</Button>
          <Button variant="primary" loading={busy} onClick={() => void submit()}>{initial ? t("dialog.apply") : t("dialog.add")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * ItemDialog creates a custom entry, or edits one: its names, an icon from
 * the server's icon set, and where it leads (a console page, or an address
 * that opens in a new tab). The server checks the target before the entry
 * joins the draft; its refusal shows at the field.
 */
export function ItemDialog({ open, initial, icons, groups, group: initialGroup, onClose, onDone, check }: {
  open: boolean;
  initial?: CustomItemFields;
  icons: string[];
  groups: { id: string; name: string }[];
  group?: string;
  onClose: () => void;
  onDone: (fields: CustomItemFields, group: string) => void;
  check: (fields: CustomItemFields, group: string) => ReturnType<Check>;
}) {
  const { t } = useTranslation("menu");
  const { t: tc } = useTranslation("common");
  const [label, setLabel] = useState<MenuText>({ en: "", zh: "" });
  const [icon, setIcon] = useState("link");
  const [kind, setKind] = useState("external");
  const [address, setAddress] = useState("");
  const [group, setGroup] = useState("");
  const [error, setError] = useState<{ field?: string; text: string }>();
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!open) return;
    setLabel(initial?.label ?? { en: "", zh: "" });
    setIcon(initial?.icon ?? icons.find((name) => name === "link") ?? icons[0] ?? "");
    setKind(initial?.target.kind ?? "external");
    setAddress((initial?.target.kind === "internal" ? initial.target.path : initial?.target.url) ?? "");
    setGroup(initialGroup ?? groups[0]?.id ?? "");
    setError(undefined);
    // Filled once per opening: the parent passes fresh objects on every render.
  }, [open]);
  const fields = (): CustomItemFields => ({
    label: { en: label.en.trim(), zh: label.zh.trim() },
    icon,
    target: kind === "internal" ? { kind, path: address.trim() } : { kind, url: address.trim() },
  });
  const submit = async () => {
    setBusy(true);
    try {
      const refusal = await check(fields(), group);
      if (refusal) setError(refusal);
      else onDone(fields(), group);
    } finally {
      setBusy(false);
    }
  };
  const targetInvalid = error?.field?.startsWith("target") || undefined;
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tc("actions.close")} className="max-w-xl">
        <DialogHeader><DialogTitle>{initial ? t("dialog.editItemTitle") : t("dialog.addItemTitle")}</DialogTitle></DialogHeader>
        <div className="flex flex-col gap-4">
          <NameFields label={label} onChange={setLabel} invalid={error?.field} />
          {!initial && (
            <label className="flex flex-col gap-1">
              <span>{t("dialog.group")}</span>
              <Select value={group} onValueChange={setGroup}>
                <SelectTrigger aria-label={t("dialog.group")} className="w-full" />
                <SelectContent>{groups.map((g) => <SelectItem key={g.id} value={g.id}>{g.name}</SelectItem>)}</SelectContent>
              </Select>
            </label>
          )}
          <div className="flex flex-col gap-1">
            <Segmented label={t("dialog.targetKind")} value={kind} onChange={(next) => { setKind(next); setError(undefined); }}
              options={[{ value: "external", label: t("dialog.external") }, { value: "internal", label: t("dialog.internal") }]} />
            <label className="flex flex-col gap-1">
              <span>{kind === "internal" ? t("dialog.path") : t("dialog.url")}</span>
              <Input aria-label={kind === "internal" ? t("dialog.path") : t("dialog.url")} value={address} aria-invalid={targetInvalid}
                placeholder={kind === "internal" ? "/deployments" : "https://wiki.example.com"} onChange={(event) => { setAddress(event.target.value); setError(undefined); }} />
            </label>
            <span className="text-label text-fg-muted">{kind === "internal" ? t("dialog.pathHint") : t("dialog.urlHint")}</span>
            {targetInvalid && <p role="alert" className="text-label text-fg-danger">{error?.text}</p>}
          </div>
          <fieldset className="flex flex-col gap-1">
            <legend className="mb-1">{t("dialog.icon")}</legend>
            <div role="radiogroup" aria-label={t("dialog.icon")} className="flex flex-wrap gap-1">
              {icons.map((name) => (
                <Button key={name} variant={icon === name ? "secondary" : "ghost"} size="md" iconOnly role="radio" aria-checked={icon === name}
                  aria-label={t(`icons.${name}`, { defaultValue: name })} title={t(`icons.${name}`, { defaultValue: name })} onClick={() => setIcon(name)}>
                  {createElement(menuIcon(name), { size: 16, strokeWidth: 1.5 })}
                </Button>
              ))}
            </div>
          </fieldset>
          {error && !targetInvalid && <Notice tone="danger" role="alert" title={error.text} />}
        </div>
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>{tc("actions.cancel")}</Button>
          <Button variant="primary" loading={busy} onClick={() => void submit()}>{initial ? t("dialog.apply") : t("dialog.add")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
