import { createElement, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Segmented } from "../../../ui-kit/Segmented";
import { Spinner } from "../../../ui-kit/Spinner";
import { consoleMenuApi, type MenuPreview as Preview, type MenuSave } from "../../../consoleMenuApi";
import { menuLabel } from "../../../app/menu/consoleMenu";
import { menuIcon } from "../../../app/menu/menuIcons";

/** PREVIEW_DELAY lets a burst of edits settle before the server is asked. */
const PREVIEW_DELAY = 300;

/**
 * MenuPreview shows the side menu each role would see with the edits so far,
 * as the server resolves it (POST /console/menu/preview), so what is
 * previewed is exactly what saving would give.
 */
export default function MenuPreview({ save, roles, onRefused }: { save: MenuSave; roles: string[]; onRefused: (error: unknown) => void }) {
  const { t, i18n } = useTranslation("menu");
  const { t: tc } = useTranslation("common");
  const language = i18n.resolvedLanguage ?? i18n.language ?? "en";
  const [role, setRole] = useState(roles[0] ?? "admin");
  const [preview, setPreview] = useState<Preview>();
  const [failed, setFailed] = useState(false);
  const body = JSON.stringify(save);
  useEffect(() => {
    const controller = new AbortController();
    const timer = setTimeout(() => {
      consoleMenuApi.preview(JSON.parse(body) as MenuSave, controller.signal).then(
        (answer) => { setPreview(answer); setFailed(false); },
        (error: unknown) => {
          if (controller.signal.aborted) return;
          setFailed(true);
          onRefused(error);
        },
      );
    }, PREVIEW_DELAY);
    return () => { clearTimeout(timer); controller.abort(); };
    // onRefused is the parent's setter; the body decides when to ask again.
  }, [body]);
  const menu = preview?.roles.find((entry) => entry.role === role)?.menu;
  return (
    <section className="flex flex-col gap-2" aria-label={t("preview.title")}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold">{t("preview.title")}</h3>
        <Segmented label={t("preview.role")} value={role} onChange={setRole}
          options={roles.map((r) => ({ value: r, label: t(`roles.${r}`, { defaultValue: r }) }))} />
      </div>
      <div className="rounded-lg border border-border bg-surface-base p-2" aria-live="polite">
        {!preview && !failed && <Spinner label={t("preview.loading")} />}
        {failed && <p className="px-2 py-1 text-label text-fg-muted">{t("preview.unavailable")}</p>}
        {menu && !failed && (
          <nav aria-label={t("preview.menuOf", { role: t(`roles.${role}`, { defaultValue: role }) })} className="flex flex-col gap-2">
            {menu.groups.map((group) => {
              const name = menuLabel(tc, language, { labelKey: group.label_key, label: group.label });
              return (
                <div key={group.id} className="flex flex-col">
                  {name && <span className="px-2 text-label text-fg-subtle">{name}</span>}
                  <ul className="flex flex-col">
                    {group.items.map((item) => (
                      <li key={item.id} className="flex items-center gap-2 px-2 py-1">
                        <span aria-hidden="true" className="text-fg-muted">{createElement(menuIcon(item.icon), { size: 16, strokeWidth: 1.5 })}</span>
                        <span className="truncate">{menuLabel(tc, language, { labelKey: item.label_key, label: item.label })}</span>
                      </li>
                    ))}
                  </ul>
                </div>
              );
            })}
            <p className="px-2 text-label text-fg-subtle">{t("preview.landing", { path: menu.landing })}</p>
          </nav>
        )}
      </div>
    </section>
  );
}
