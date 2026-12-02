import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Checkbox } from "../../components/ui/checkbox";
import { Notice } from "../../ui-kit/Notice";
import { capabilityOptional, capabilityRisk, capabilityTitle } from "./AppCatalogCapabilities";

/** What the risky permissions of an app are ticked against, and what the server told about them. */
export interface AppGrantBoxesProps {
  /** The risky permissions to list, in the server's order. */
  names: string[];
  /** The ones ticked. */
  grants: string[];
  onToggle: (name: string, granted: boolean) => void;
  /** Permissions the server refused for; named in a notice and marked until ticked. */
  missing?: string[];
  /** Permissions the file adds to the installed app; marked new. */
  added?: string[];
  /** Permissions the installed app holds now (the server's granted flags); marked. */
  current?: string[];
  /** Show the sentence of a permission that may stay ungranted, where the dialog has one. */
  optionalHints?: boolean;
  disabled?: boolean;
}

/**
 * The risky permissions of an app, each behind its own box with its risk in
 * one sentence. The boxes say nothing about which may stay unticked: the
 * server refuses the rest (APP_GRANTS_MISSING), and the refusal is shown here
 * by name.
 */
export default function AppGrantBoxes({ names, grants, onToggle, missing = [], added = [], current = [], optionalHints = false, disabled }: AppGrantBoxesProps) {
  const { t } = useTranslation("apps");
  return (
    <div className="flex flex-col gap-2">
      {missing.length > 0 && (
        <Notice tone="danger" role="alert" title={t("import.grantsMissing", { names: missing.map((name) => capabilityTitle(t, name)).join(", ") })} />
      )}
      <ul className="flex flex-col gap-3">
        {names.map((name) => {
          const id = `app-grant-${name}`;
          const optional = optionalHints ? capabilityOptional(t, name) : "";
          return (
            <li key={name}>
              <label className="flex items-start gap-2">
                <Checkbox id={id} name="grants" value={name} checked={grants.includes(name)} disabled={disabled}
                  aria-invalid={missing.includes(name) && !grants.includes(name) ? true : undefined}
                  aria-label={capabilityTitle(t, name)} aria-describedby={`${id}-risk`}
                  onCheckedChange={(checked) => onToggle(name, checked === true)} />
                <span className="flex min-w-0 flex-col">
                  <span className="flex flex-wrap items-center gap-2 font-medium">
                    {capabilityTitle(t, name)}
                    {added.includes(name) && <Badge status="info">{t("import.newPermission")}</Badge>}
                    {current.includes(name) && <Badge status="neutral">{t("import.alreadyGranted")}</Badge>}
                  </span>
                  <span id={`${id}-risk`} className="text-label text-fg-muted">
                    {capabilityRisk(t, name)}
                    {optional && <span className="block">{optional}</span>}
                  </span>
                </span>
              </label>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/** The new list of ticked names after name is toggled, kept in the order of names. */
export function toggledGrants(names: string[], grants: string[], name: string, granted: boolean): string[] {
  return names.filter((item) => (item === name ? granted : grants.includes(item)));
}
