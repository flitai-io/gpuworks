import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import type { AppCapability } from "../../appsApi";

/**
 * A permission's title and its one-sentence risk, in the reader's language
 * (apps capability.<name>.name and .risk; platform.jobs is one key with a dot).
 * A name this console has no text for shows as the server wrote it.
 */
export function capabilityTitle(t: TFunction, name: string): string {
  return t(`capability.${name}.name`, { ns: "apps", defaultValue: name });
}

export function capabilityRisk(t: TFunction, name: string): string {
  return t(`capability.${name}.risk`, { ns: "apps", defaultValue: "" });
}

/** The extra sentence some permissions carry in the import dialog, e.g. what an ungranted console_origin means; "" when there is none. */
export function capabilityOptional(t: TFunction, name: string): string {
  return t(`capability.${name}.optional`, { ns: "apps", defaultValue: "" });
}

/** The names of the risky permissions among capabilities, in the server's order. */
export function riskyNames(capabilities: AppCapability[]): string[] {
  return capabilities.filter((capability) => capability.risky).map((capability) => capability.name);
}

/**
 * The app's permissions: each one's title and risk, and for a risky one
 * whether it is granted. The server decides which are risky and which are
 * granted; the console only lists them. An informational one carries no
 * granted flag of its own (the server sends true), so none is shown.
 */
export default function AppCapabilityList({ capabilities, label }: { capabilities: AppCapability[]; label?: string }) {
  const { t } = useTranslation("apps");
  return (
    <ul aria-label={label ?? t("catalog.permissions")} className="flex flex-col gap-2">
      {capabilities.map((capability) => (
        <li key={capability.name} className="flex min-w-0 flex-col gap-0.5">
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{capabilityTitle(t, capability.name)}</span>
            {capability.risky && (
              <Badge status={capability.granted ? "warning" : "neutral"}>{t(capability.granted ? "catalog.granted" : "catalog.notGranted")}</Badge>
            )}
          </span>
          <span className="text-label text-fg-muted">{capabilityRisk(t, capability.name)}</span>
        </li>
      ))}
    </ul>
  );
}
