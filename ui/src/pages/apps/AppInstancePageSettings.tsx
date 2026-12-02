import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "../../components/ui/detail-list";
import DetailSection from "../../components/detail/DetailSection";
import { Notice } from "../../ui-kit/Notice";
import { formatBytes } from "../../format";
import { formatTime } from "../../i18n/datetime";
import type { AppInstance, AppInstanceDetail } from "../../appsApi";
import AppAccessInfo from "./AppAccessInfo";
import AppDataDirs from "./AppDataDirs";
import { appsDocsURL } from "./appDisplay";
import { appEntry } from "./appEntry";

/** How the instance's web interface is reached, as the server gives it. */
export function AppEntryFacts({ instance }: { instance: AppInstance }) {
  const { t, i18n } = useTranslation("apps");
  const entry = appEntry(instance);
  switch (entry.kind) {
    case "path":
      return <span>{t("entry.path")} <code className="break-all">{entry.path}</code></span>;
    case "ticket":
      return <span>{t("entry.port", { port: instance.entry_port })}</span>;
    case "noPort":
      return (
        <Notice tone="warning" title={t("entry.noPort")}
          action={<Button asChild variant="link" size="sm"><a href={appsDocsURL(i18n.language)} target="_blank" rel="noopener noreferrer">{t("entry.docs")}</a></Button>}>
          {t("entry.noPortFix")}
        </Notice>
      );
    default:
      return <span className="text-fg-muted">{t("entry.none")}</span>;
  }
}

/**
 * The instance page's settings tab: how its web interface is reached, its
 * access to deployed models (the gateway key, revealed and reset on request),
 * its data directories, its code sandbox and its basic facts. The ports and
 * the generation, which only matter when something goes wrong, sit under
 * Advanced.
 */
export default function AppInstancePageSettings({ instance, onChanged }: { instance: AppInstanceDetail; onChanged: () => void }) {
  const { t } = useTranslation("apps");
  // An instance with nothing to open, start or stop runs no container: it is where its jobs run.
  const container = ["open", "start", "stop", "restart"].some((action) => instance.actions.includes(action));
  return (
    <div className="flex flex-col gap-6">
      {container && (
        <DetailSection title={t("instancePage.settings.entry")}>
          <AppEntryFacts instance={instance} />
        </DetailSection>
      )}
      <DetailSection title={t("instancePage.settings.access")}>
        <AppAccessInfo instance={instance} onChanged={onChanged} />
      </DetailSection>
      <DetailSection title={t("instancePage.settings.dataDirs")}>
        <AppDataDirs instance={instance} />
      </DetailSection>
      {(instance.sandbox.available || instance.sandbox.reason) && (
        <DetailSection title={t("instancePage.settings.sandbox")}>
          {instance.sandbox.available ? (
            <span>{t("details.sandboxFacts", { count: instance.sandbox.containers, memory: formatBytes(instance.sandbox.memory_bytes) })}</span>
          ) : (
            <Notice tone="warning" title={t("details.sandboxUnavailable")}>{instance.sandbox.reason}</Notice>
          )}
        </DetailSection>
      )}
      <DetailSection title={t("instancePage.settings.basics")}>
        <DetailList>
          <DetailListItem><DetailListLabel>{t("instancePage.settings.id")}</DetailListLabel><DetailListValue><code>{instance.id}</code></DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("instancePage.settings.node")}</DetailListLabel><DetailListValue>{instance.node_name || instance.node_uuid || t("instancePage.settings.unassigned")}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("instancePage.settings.storage")}</DetailListLabel><DetailListValue>{instance.storage_name || (instance.storage_id ? `#${instance.storage_id}` : t("instancePage.settings.noStorage"))}</DetailListValue></DetailListItem>
          <DetailListItem><DetailListLabel>{t("instancePage.settings.created")}</DetailListLabel><DetailListValue>{formatTime(instance.created_at)}</DetailListValue></DetailListItem>
        </DetailList>
      </DetailSection>
      <details className="flex flex-col gap-2">
        <summary className="cursor-pointer font-semibold">{t("instancePage.settings.advanced")}</summary>
        <div className="mt-2">
          <DetailList>
            <DetailListItem><DetailListLabel>{t("instancePage.settings.ports")}</DetailListLabel><DetailListValue>{t("instancePage.settings.portsValue", { web: instance.web_port || "—", gateway: instance.gateway_port || "—" })}</DetailListValue></DetailListItem>
            <DetailListItem><DetailListLabel>{t("instancePage.settings.generation")}</DetailListLabel><DetailListValue>{instance.generation}</DetailListValue></DetailListItem>
          </DetailList>
        </div>
      </details>
    </div>
  );
}
