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

/**
 * The app's permissions: each one's title and risk, and for a risky one
 * whether it is granted. The server decides which are risky and which are
 * granted; the console only lists them.
 */
export default function AppCapabilityList({ capabilities }: { capabilities: AppCapability[] }) {
  const { t } = useTranslation("apps");
  return (
    <ul aria-label={t("catalog.permissions")} className="flex flex-col gap-2">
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
