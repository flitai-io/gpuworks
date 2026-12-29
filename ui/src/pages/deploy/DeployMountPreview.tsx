import { useTranslation } from "react-i18next";
import type { RuntimeMount } from "../../api";
import CopyButton from "../../components/CopyButton";

export function mountClipboardText(mounts: RuntimeMount[]): string {
  if (!mounts.length) return "";
  return [
    "# Mounts (runtime configuration)",
    ...mounts.map((mount) => `# ${JSON.stringify(mount)}`),
  ].join("\n");
}

export default function DeployMountPreview({
  mounts,
  copyLabel,
}: {
  mounts: RuntimeMount[];
  copyLabel?: string;
}) {
  const { t } = useTranslation("deploy");
  if (!mounts.length) return null;
  return (
    <div className="deploy-mount-preview">
      <div className="deploy-mount-preview-heading">
        <strong>{t("runtimeCommand.mounts")}</strong>
        {copyLabel && (
          <CopyButton
            size="small"
            label={copyLabel}
            text={() => mountClipboardText(mounts)}
          />
        )}
      </div>
      <div className="deploy-mount-list">
        {mounts.map((mount, index) => (
          <div className="deploy-mount-row" key={`${mount.target}:${index}`}>
            <span className="inline-flex items-center flex-wrap gap-[6px]">
              <span className="text-fg-muted">
                {mount.source != null
                  ? t("runtimeCommand.source")
                  : t("runtimeCommand.volume")}
              </span>
              <code>
                {mount.source ?? mount.volume ?? ""}
              </code>
              <span aria-hidden="true">→</span>
              <span className="text-fg-muted">
                {t("runtimeCommand.target")}
              </span>
              <code>{mount.target}</code>
              <span>
                {t(
                  mount.read_only
                    ? "runtimeCommand.readOnly"
                    : "runtimeCommand.readWrite",
                )}
              </span>
              <span className="text-fg-muted">
                {t("runtimeCommand.purpose")}
              </span>
              <code>{mount.purpose ?? ""}</code>
            </span>
          </div>
        ))}
      </div>
    </div>
  );
}
