import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "../../components/ui/card";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import type { AppCatalogEntry } from "../../appsApi";
import { useAppText } from "./appDisplay";

/** The facts of an installed app as tags: where it came from, trust, how it is opened, what it needs. */
export function AppCatalogTags({ entry }: { entry: AppCatalogEntry }) {
  const { t } = useTranslation("apps");
  return (
    <div className="flex flex-wrap gap-1">
      <Badge status="neutral">{t(`source.${entry.source}`, { defaultValue: entry.source })}</Badge>
      {entry.trusted && <Badge status="info">{t("catalog.trusted")}</Badge>}
      <Badge status="neutral">{t(`entryMode.${entry.entry_mode}`, { defaultValue: entry.entry_mode })}</Badge>
      {entry.gateway && <Badge status="neutral">{t("catalog.gateway")}</Badge>}
      {entry.sandbox && <Badge status="neutral">{t("catalog.sandbox")}</Badge>}
      {entry.data && <Badge status="neutral">{t("catalog.data")}</Badge>}
      {entry.jobs.length > 0 && <Badge status="neutral">{t("catalog.jobs", { count: entry.jobs.length })}</Badge>}
    </div>
  );
}

/**
 * AppCatalogCard is one installed app: its title and description in the
 * console's language, its facts, how many instances it has, and the actions
 * on it. Every app gets instances (one of an app with only jobs holds the
 * data its jobs use); deleting is refused by the server while instances
 * exist, and the refusal shows in the confirmation. A server that says an
 * app cannot be removed (removable: false) gets no delete button.
 */
export default function AppCatalogCard({ entry, onCreate, onDetails, onInstances, onDelete }: {
  entry: AppCatalogEntry;
  onCreate: () => void;
  onDetails: () => void;
  onInstances: () => void;
  onDelete: () => Promise<unknown>;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const title = text(entry.title, entry.name);
  return (
    <article aria-label={title} className="h-full min-w-0">
      <Card className="h-full min-w-0 border border-border-subtle">
        <CardHeader>
          <CardTitle className="max-w-full break-all">{title}</CardTitle>
          <code className="text-label text-fg-muted">{entry.name}</code>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <CardDescription className="line-clamp-3">{text(entry.description)}</CardDescription>
          <AppCatalogTags entry={entry} />
          <Button variant="link" className="self-start p-0" onClick={onInstances}>{t("catalog.instances", { count: entry.instances })}</Button>
        </CardContent>
        <CardFooter className="mt-auto flex-wrap gap-2 px-4 pb-4 pt-3">
          <Button variant="primary" onClick={onCreate}>{t("catalog.create")}</Button>
          <Button variant="secondary" onClick={onDetails}>{t("catalog.details")}</Button>
          {entry.removable && (
            <ConfirmPopover
              destructive
              title={t("catalog.deleteTitle", { app: title })}
              confirmText={t("actions.delete")}
              onConfirm={onDelete}
              trigger={<Button variant="ghost">{t("actions.delete")}</Button>}
            >
              <p>{t("catalog.deleteContent")}</p>
            </ConfirmPopover>
          )}
        </CardFooter>
      </Card>
    </article>
  );
}
