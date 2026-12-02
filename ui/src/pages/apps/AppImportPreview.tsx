import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Checkbox } from "../../components/ui/checkbox";
import { Notice } from "../../ui-kit/Notice";
import type { AppPreview } from "../../appsApi";
import { capabilityRisk, capabilityTitle } from "./AppCatalogCapabilities";
import { useAppText } from "./appDisplay";
import { TermHelp } from "./TermHelp";

const EFFECT_TONES: Record<string, BadgeStatus> = { restart: "warning", none: "neutral", blocked: "danger" };

/**
 * The risky permissions an import asks the administrator to grant: those the
 * file asks for that are not granted yet, and any the server says this file
 * adds. The server derives both; this only filters its list.
 */
export function permissionsToGrant(preview: AppPreview): string[] {
  const added = new Set(preview.changes.capabilities_added);
  return preview.capabilities.filter((capability) => capability.risky && (!capability.granted || added.has(capability.name))).map((capability) => capability.name);
}

/**
 * AppImportPreview is the second step of an import: which app the file is,
 * what importing changes (new or replaced, the instances that restart or
 * cannot take the file) and the risky permissions to grant, each behind its
 * own box that starts unticked.
 */
export default function AppImportPreview({ preview, grants, onToggle, missing }: {
  preview: AppPreview;
  /** The permissions ticked. */
  grants: string[];
  onToggle: (name: string, granted: boolean) => void;
  /** Permissions the server refused the import for; marked until ticked. */
  missing: string[];
}) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const toGrant = permissionsToGrant(preview);
  const added = new Set(preview.changes.capabilities_added);
  const alreadyGranted = preview.capabilities.filter((capability) => capability.risky && !toGrant.includes(capability.name));
  const blocked = preview.changes.instances.filter((instance) => instance.effect === "blocked");
  const change = preview.changes.new ? "new" : preview.changes.unchanged ? "unchanged" : "replace";
  return (
    <div className="flex flex-col gap-4">
      {preview.app && (
        <div className="flex min-w-0 flex-col gap-1">
          <span className="flex flex-wrap items-baseline gap-2">
            <span className="text-title font-semibold">{text(preview.app.title, preview.app.name)}</span>
            <code className="text-label text-fg-muted">{preview.app.name}</code>
          </span>
          <span className="text-fg-muted">{text(preview.app.description)}</span>
        </div>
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
      {(toGrant.length > 0 || alreadyGranted.length > 0) && (
        <section aria-label={t("import.permissions")} className="flex flex-col gap-2">
          <h3 className="flex items-center gap-2 font-semibold">{t("import.permissions")}<TermHelp term="permission" /></h3>
          {missing.length > 0 && (
            <Notice tone="danger" role="alert" title={t("import.grantsMissing", { names: missing.map((name) => capabilityTitle(t, name)).join(", ") })} />
          )}
          <ul className="flex flex-col gap-3">
            {toGrant.map((name) => {
              const id = `app-grant-${name}`;
              return (
                <li key={name}>
                  <label className="flex items-start gap-2">
                    <Checkbox id={id} name="grants" value={name} checked={grants.includes(name)} aria-invalid={missing.includes(name) && !grants.includes(name) ? true : undefined}
                      aria-label={capabilityTitle(t, name)} aria-describedby={`${id}-risk`}
                      onCheckedChange={(checked) => onToggle(name, checked === true)} />
                    <span className="flex min-w-0 flex-col">
                      <span className="flex flex-wrap items-center gap-2 font-medium">
                        {capabilityTitle(t, name)}
                        {added.has(name) && <Badge status="info">{t("import.newPermission")}</Badge>}
                      </span>
                      <span id={`${id}-risk`} className="text-label text-fg-muted">{capabilityRisk(t, name)}</span>
                    </span>
                  </label>
                </li>
              );
            })}
            {alreadyGranted.map((capability) => (
              <li key={capability.name} className="flex flex-col pl-7">
                <span className="flex flex-wrap items-center gap-2"><span className="font-medium">{capabilityTitle(t, capability.name)}</span><Badge status="neutral">{t("import.alreadyGranted")}</Badge></span>
              </li>
            ))}
          </ul>
        </section>
      )}
    </div>
  );
}
