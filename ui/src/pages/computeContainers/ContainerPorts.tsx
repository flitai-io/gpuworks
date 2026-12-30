import { useState } from "react";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainer, type ComputeContainerPort, type PortVisibility } from "../../computeContainerApi";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import CopyButton from "../../components/CopyButton";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { TableAction } from "../../components/resourceTable/TableAction";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { message } from "../../ui-kit/feedback";
import { codeText } from "./containerDisplay";
import { openContainerPort } from "./openPort";
import PortPasswordDialog from "./PortPasswordDialog";
import PortFields, { emptyPort, portComplete, portRequest, visibilityOptions } from "./PortFields";

export default function ContainerPorts({ container, publicPorts, onChanged }: { container: ComputeContainer; publicPorts: boolean; onChanged: () => void }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const [draft, setDraft] = useState(() => emptyPort(publicPorts));
  const [adding, setAdding] = useState(false);
  const [passwordOf, setPasswordOf] = useState<number | null>(null);
  const canEdit = container.actions.includes("edit_ports");
  const canOpen = container.actions.includes("open_port");

  const attempt = async (call: () => Promise<unknown>) => {
    try {
      await call();
      onChanged();
      return true;
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
      return false;
    }
  };
  const add = async () => {
    setAdding(true);
    if (await attempt(() => computeContainerApi.addPort(container.id, portRequest(draft)))) setDraft(emptyPort(publicPorts));
    setAdding(false);
  };

  const columns: ResourceColumn<ComputeContainerPort>[] = [
    { key: "port", title: t("port.number"), width: 130, role: "name", render: (_: unknown, row) => <><div>{row.port}</div><div className="text-label text-fg-muted">{`${row.name} · ${row.protocol.toUpperCase()}`}</div></> },
    {
      key: "address", title: t("drawer.access"), width: 240, lines: 2,
      render: (_: unknown, row) => row.url || row.address
        ? row.url || row.address
        : <span className="text-fg-muted">{row.unavailable ? codeText(tCommon, row.unavailable) : t("port.noAddress")}</span>,
    },
    {
      key: "visibility", title: t("port.visibility"), width: 130,
      render: (_: unknown, row) => {
        if (!canEdit || row.protocol !== "http") return visibilityOptions(t, true).find((option) => option.value === row.visibility)?.label;
        const options = visibilityOptions(t, publicPorts);
        return <OptionSelect size="sm" aria-label={t("port.visibilityOf", { port: row.port })} value={row.visibility} options={options}
          onChange={(value) => value === "password" ? setPasswordOf(row.port) : void attempt(() => computeContainerApi.setPortVisibility(container.id, row.port, { visibility: value as PortVisibility }))} />;
      },
    },
    {
      key: "actions", title: t("columns.actions"), width: 140, role: "actions",
      render: (_: unknown, row) => (
        <span className="inline-flex items-center gap-1">
          {canOpen && row.url && <TableAction icon="external" label={t("port.open", { port: row.port })} onClick={() => void attempt(() => openContainerPort(container.id, row.port))} />}
          {(row.url || row.address) && <CopyButton size="small" label={t("port.copy", { port: row.port })} text={row.url || row.address} />}
          {canEdit && row.visibility === "password" && <TableAction icon="apiKeys" label={t("port.changePassword", { port: row.port })} onClick={() => setPasswordOf(row.port)} />}
          {canEdit && (
            <ConfirmPopover destructive title={t("port.removeTitle", { port: row.port })} onConfirm={async () => { await computeContainerApi.removePort(container.id, row.port); onChanged(); }}
              trigger={<TableAction icon="delete" label={t("port.remove", { port: row.port })} />} />
          )}
        </span>
      ),
    },
  ];

  return (
    <section aria-label={t("drawer.ports")} className="flex flex-col gap-2">
      <h3 className="text-body font-semibold">{t("drawer.ports")}</h3>
      <ResourceTable<ComputeContainerPort> embedded tableId="compute-container-ports" rowKey="port" columns={columns} data={container.ports} emptyDescription={t("port.none")} />
      {canEdit && (
        <PortFields value={draft} onChange={setDraft} publicPorts={publicPorts}>
          <Button variant="secondary" loading={adding} disabled={!portComplete(draft)} onClick={() => void add()}>{t("port.add")}</Button>
        </PortFields>
      )}
      {passwordOf !== null && <PortPasswordDialog id={container.id} port={passwordOf} onClose={() => setPasswordOf(null)} onDone={onChanged} />}
    </section>
  );
}
