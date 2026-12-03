import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Notice } from "../../ui-kit/Notice";
import type { AppPreview } from "../../appsApi";
import AppCapabilityList, { riskyNames } from "./AppCatalogCapabilities";
import AppGrantBoxes from "./AppGrantBoxes";
import { useAppText } from "./appDisplay";
import { TermHelp } from "./TermHelp";

const EFFECT_TONES: Record<string, BadgeStatus> = { restart: "warning", none: "neutral", blocked: "danger" };

/**
 * AppImportPreview is the second step of an import: which app the file is,
 * what importing changes (new or replaced, the instances that restart or
 * cannot take the file), the risky permissions to grant, each behind its own
 * box that starts unticked, and the permissions that are only for information.
 * The server says which permission is risky; the console lists them.
 */
export default function AppImportPreview({ preview, grants, onToggle, missing, disabled }: {
  preview: AppPreview;
  /** The permissions ticked. */
  grants: string[];
  onToggle: (name: string, granted: boolean) => void;
  /** Permissions the server refused the import for; marked until ticked. */
  missing: string[];
  disabled?: boolean;
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const risky = riskyNames(preview.capabilities);
  const informational = preview.capabilities.filter((capability) => !capability.risky);
  const current = preview.capabilities.filter((capability) => capability.risky && capability.granted).map((capability) => capability.name);
  const blocked = preview.changes.instances.filter((instance) => instance.effect === "blocked");
  const change = preview.changes.new ? "new" : preview.changes.unchanged ? "unchanged" : "replace";
  const version = preview.changes.version;
  return (
    <div className="flex flex-col gap-4">
      {preview.app && (
        <div className="flex min-w-0 flex-col gap-1">
          <span className="flex flex-wrap items-baseline gap-2">
            <span className="text-title font-semibold">{text(preview.app.title, preview.app.name)}</span>
            <code className="text-label text-fg-muted">{preview.app.name}</code>
          </span>
          <span className="text-fg-muted">{text(preview.app.description)}</span>
          {preview.app.version && <span className="text-label">{t("versions.fileVersion", { version: preview.app.version })}</span>}
          {preview.app.changelog && text(preview.app.changelog) && (
            <p aria-label={t("versions.changelog")} className="whitespace-pre-line text-label text-fg-muted">{text(preview.app.changelog)}</p>
          )}
        </div>
      )}
      {version && (
        <section aria-label={t("versions.change")} className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{t("versions.change")}</span>
          <span>{t("versions.fromTo", { from: version.from || t("versions.none"), to: version.to || t("versions.none") })}</span>
          <Badge status={version.kind === "downgrade" ? "warning" : "neutral"}>{t(`versions.kind.${version.kind}`, { defaultValue: version.kind })}</Badge>
          {version.refused && <Notice tone="warning" title={t("versions.refusedTitle")}>{t("versions.refused", { from: version.from })}</Notice>}
        </section>
      )}
      <section aria-label={t("import.changes")} className="flex flex-col gap-2">
        <h3 className="font-semibold">{t("import.changes")}</h3>
        <p>{t(`import.change.${change}`)}</p>
        {preview.changes.instances.length > 0 && (
          <ul aria-label={t("import.instances")} className="flex flex-col gap-1">
            {preview.changes.instances.map((instance) => (
              <li key={instance.id} className="flex flex-wrap items-center gap-2">
                <span className="font-medium">{instance.name}</span>
                <Badge status={EFFECT_TONES[instance.effect] ?? "neutral"}>{t(`import.effect.${instance.effect}`, { defaultValue: instance.effect })}</Badge>
                {instance.lacks.length > 0 && (
                  <span className="text-label text-fg-muted">{instance.lacks.map((lack) => t(`import.lacks.${lack}`, { defaultValue: lack })).join(", ")}</span>
                )}
              </li>
            ))}
          </ul>
        )}
        {blocked.length > 0 && <Notice tone="warning" title={t("import.blockedNotice", { count: blocked.length })} />}
      </section>
      {preview.capabilities.length > 0 && (
        <section aria-label={t("import.permissions")} className="flex flex-col gap-3">
          <h3 className="flex items-center gap-2 font-semibold">{t("import.permissions")}<TermHelp term="permission" /></h3>
          {risky.length > 0 && (
            <div className="flex flex-col gap-2">
              <h4 className="font-medium">{t("import.toGrant")}</h4>
              <p className="text-label text-fg-muted">{t("import.toGrantHint")}</p>
              <AppGrantBoxes names={risky} grants={grants} onToggle={onToggle} missing={missing} added={preview.changes.capabilities_added}
                current={current} optionalHints disabled={disabled} />
            </div>
          )}
          {informational.length > 0 && (
            <div className="flex flex-col gap-2">
              <h4 className="font-medium">{t("import.informational")}</h4>
              <AppCapabilityList capabilities={informational} label={t("import.informational")} />
            </div>
          )}
        </section>
      )}
    </div>
  );
}
