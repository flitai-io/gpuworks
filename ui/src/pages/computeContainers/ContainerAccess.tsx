import { useTranslation } from "react-i18next";
import type { ComputeContainer } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import CopyButton from "../../components/CopyButton";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import ContainerKeys from "./ContainerKeys";
import { containerTerminalPath } from "./terminalPath";

function Command({ title, text, copyLabel }: { title: string; text: string; copyLabel: string }) {
  return (
    <div>
      <div className="flex items-center justify-between gap-2">
        <span className="text-label text-fg-muted">{title}</span>
        <CopyButton size="small" label={copyLabel} text={text} />
      </div>
      <pre className="m-0 overflow-x-auto rounded-md border border-border bg-surface-raised px-3 py-2">{text}</pre>
    </div>
  );
}

/** The ways in: SSH, and the console's terminal where the server offers it. */
export default function ContainerAccess({ container, onChanged }: { container: ComputeContainer; onChanged: () => void }) {
  const { t } = useTranslation("computeContainers");
  return (
    <section aria-label={t("drawer.access")} className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-body font-semibold">{t("drawer.access")}</h3>
        {container.actions.includes("connect") && (
          <Button asChild variant="secondary" leadingIcon={ConsoleIcon.terminal}>
            <a href={containerTerminalPath(container.id)} target="_blank" rel="noopener noreferrer">{t("action.terminal")}</a>
          </Button>
        )}
      </div>
      {container.ssh_gateway
        ? (
          <>
            {container.ssh_command
              ? (
                <>
                  <Command title={t("drawer.sshCommand")} text={container.ssh_command} copyLabel={t("drawer.copyCommand")} />
                  <Command title={t("drawer.sshConfig")} text={container.ssh_config} copyLabel={t("drawer.copyConfig")} />
                </>
              )
              : <p className="text-fg-muted">{t("drawer.sshNotRunning")}</p>}
            <ContainerKeys container={container} onChanged={onChanged} />
          </>
        )
        : <p className="text-fg-muted">{t("drawer.noSSH")}</p>}
    </section>
  );
}
