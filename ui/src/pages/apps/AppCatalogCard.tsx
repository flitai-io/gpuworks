import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router-dom";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Card, CardContent, CardDescription, CardFooter, CardHeader, CardTitle } from "../../components/ui/card";
import { DropdownContent, DropdownMenu, DropdownTrigger } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import type { AppCatalogEntry, AppInstance } from "../../appsApi";
import AppIcon from "./AppCatalogIcon";
import { useAppText } from "./appDisplay";
import { appInstancePath } from "./appEntry";

/**
 * Open on a card: the instance's page when exactly one can be opened, else a
 * menu of the instances that can. The server's `open` action decides which.
 */
function OpenButton({ instances }: { instances: AppInstance[] }) {
  const { t } = useTranslation("apps");
  const navigate = useNavigate();
  if (instances.length === 1) {
    return <Button asChild variant="primary"><Link to={appInstancePath(instances[0].id)}>{t("catalog.open")}</Link></Button>;
  }
  return (
    <DropdownMenu>
      <DropdownTrigger render={<Button variant="primary" trailingIcon={ConsoleIcon.chevronDown}>{t("catalog.open")}</Button>} />
      <DropdownContent align="start">
        {instances.map((instance, index) => (
          <MenuItem key={instance.id} index={index} label={instance.name} onSelect={() => navigate(appInstancePath(instance.id))} />
        ))}
      </DropdownContent>
    </DropdownMenu>
  );
}

/**
 * AppCatalogCard is one installed app: its icon, title and description in the
 * console's language, a line of facts (how many of its instances run, what
 * its jobs need, where it came from) and the actions on it. Open is the main
 * step while an instance can be opened, else creating one is.
 */
export default function AppCatalogCard({ entry, instances, onCreate, onUpgrade, onDetails }: {
  entry: AppCatalogEntry;
  /** The app's instances as the server lists them. */
  instances: AppInstance[];
  onCreate: () => void;
  /** Opens the install of the newer version the server says is available; absent when none is. */
  onUpgrade?: () => void;
  onDetails: () => void;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const title = text(entry.title, entry.name);
  const running = instances.filter((instance) => instance.state === "running").length;
  const openable = instances.filter((instance) => instance.actions.includes("open"));
  const needsGPU = entry.jobs.some((job) => job.gpus > 0);
  return (
    <article aria-label={title} className="h-full min-w-0">
      <Card className="h-full min-w-0 border border-border-subtle">
        <CardHeader className="flex-row items-center gap-3">
          <AppIcon name={entry.name} title={title} icon={entry.icon} />
          <div className="flex min-w-0 flex-col">
            <CardTitle className="max-w-full break-all">{title}</CardTitle>
            <code className="truncate text-label text-fg-muted">{entry.name}</code>
          </div>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <CardDescription className="truncate" title={text(entry.description)}>{text(entry.description)}</CardDescription>
          <div role="group" className="flex flex-wrap items-center gap-x-2 gap-y-1 text-label text-fg-muted" aria-label={t("catalog.facts")}>
            {entry.instances > 0 ? (
              <Button asChild variant="link" size="sm" className="p-0"><Link to={`/apps/instances?app=${encodeURIComponent(entry.name)}`}>{t("catalog.instancesRunning", { count: entry.instances, running })}</Link></Button>
            ) : (
              <span>{t("catalog.noInstances")}</span>
            )}
            {entry.jobs.length > 0 && <><span aria-hidden="true">·</span><span>{t("catalog.jobs", { count: entry.jobs.length })}</span></>}
            {needsGPU && <><span aria-hidden="true">·</span><span>{t("catalog.needsGpu")}</span></>}
            <span aria-hidden="true">·</span>
            <span>{t(`source.${entry.source}`, { defaultValue: entry.source })}</span>
            {entry.version && <><span aria-hidden="true">·</span><span>{t("versions.short", { version: entry.version })}</span></>}
            {entry.update_available && <Badge status="info">{t("versions.updateAvailable", { version: entry.update_available.version })}</Badge>}
          </div>
        </CardContent>
        <CardFooter className="mt-auto flex-wrap gap-2 px-4 pb-4 pt-3">
          {openable.length > 0 && <OpenButton instances={openable} />}
          <Button variant={openable.length > 0 ? "secondary" : "primary"} onClick={onCreate}>{t("catalog.create")}</Button>
          {onUpgrade && entry.update_available && <Button variant="secondary" onClick={onUpgrade}>{t("available.upgrade", { version: entry.update_available.version })}</Button>}
          <Button variant="ghost" onClick={onDetails}>{t("catalog.details")}</Button>
        </CardFooter>
      </Card>
    </article>
  );
}
