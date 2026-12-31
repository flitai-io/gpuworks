import { useTranslation } from "react-i18next";
import type { ComputeContainerDoorState } from "../../../computeContainerApi";
import { Notice } from "../../../ui-kit/Notice";

/** What became of one way in: which addresses could not be bound, or how to find out whether a firewall is in the way. */
export default function DoorStatus({ name, door }: { name: string; door: ComputeContainerDoorState }) {
  const { t } = useTranslation("settings");
  if (door.failures.length > 0) {
    return (
      <Notice tone={door.listening ? "warning" : "danger"} title={t(door.listening ? "computeContainers.entry.someFailed" : "computeContainers.entry.notListening", { name })}>
        {door.failures.slice(0, 5).map((failure) => <div key={failure.address}>{t(`computeContainers.entry.reason.${failure.reason}`, { address: failure.address, message: failure.message })}</div>)}
        {door.failures.length > 5 && <div>{t("computeContainers.entry.more", { count: door.failures.length - 5 })}</div>}
      </Notice>
    );
  }
  if (!door.listening) return <Notice tone="info" title={t("computeContainers.entry.starting", { name })} />;
  // A wildcard domain is served at the console's own address, which works if this page does.
  if (door.host.startsWith("*.")) return <Notice tone="success" title={t("computeContainers.entry.byDomain", { name, host: door.host })} />;
  return (
    <Notice tone="success" title={t("computeContainers.entry.listening", { name })}>
      {t("computeContainers.entry.firewall")} <code className="break-all">{`nc -vz ${door.host} ${door.port}`}</code>
    </Notice>
  );
}
