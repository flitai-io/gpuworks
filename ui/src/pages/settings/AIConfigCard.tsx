import { TableAction } from "@/components/resourceTable/TableAction";
import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type AIConfig } from "../../api";
import ResourceTable, { type ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import ClippedText from "../../ui-kit/ClippedText";
import { ConfirmPopover } from "../../ui-kit/ConfirmPopover";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import AIConfigModal, { presetLabel } from "./AIConfigModal";
import SettingsSection from "./SettingsSection";

/**
 * externalHost is the host an AI endpoint sends data to, or "" when the
 * endpoint is this platform itself (a model served here, reached through its
 * own gateway) - then nothing leaves the platform.
 */
export function externalHost(baseURL: string, origin: string = window.location.origin): string {
  try {
    const url = new URL(baseURL, origin);
    return url.origin === new URL(origin).origin ? "" : url.host;
  } catch {
    return baseURL;
  }
}

/**
 * AICard lists the AI services the assistant can use and edits them in place:
 * every field of a stored service is editable, and the key is replaced only
 * when a new one is typed.
 */
export default function AICard() {
  const { t } = useTranslation("settings");
  const [configs, setConfigs] = useState<AIConfig[]>([]);
  const [addOpen, setAddOpen] = useState(false);
  const [editing, setEditing] = useState<AIConfig | null>(null);

  const load = useCallback(
    () => api.aiConfigs().then((list) => setConfigs(list.items)).catch(() => {}),
    [],
  );
  // The assistant uses the stored default, and the server guarantees there is
  // exactly one while any service is stored: a create, an edit and a delete all
  // keep that rule, and the database refuses a second mark. So the notice names
  // the row the traffic goes to, and there is nothing to guess at - the
  // fallback this once had picked the first row of the list, which is the newest
  // one, while the server's own reader fell back to the oldest; the notice could
  // name a host the assistant never called.
  const active = configs.find((c) => c.is_default);
  const egressHost = active ? externalHost(active.base_url) : "";
  useEffect(() => {
    load();
  }, [load]);

  const del = async (id: number) => {
    try {
      const answer = await api.deleteAIConfig(id);
      // The service the operator deleted may have been the one in use; the
      // server names the one that took over, so the console tells them rather
      // than letting the egress notice above change host without a word.
      const promoted = configs.find((c) => c.id === answer?.promoted_id);
      message.success(promoted ? t("ai.deletedPromoted", { name: promoted.name }) : t("ai.deleted"));
      load();
    } catch (e) {
      message.error(t("error.delete", { detail: (e as Error).message }));
    }
  };

  const close = () => {
    setAddOpen(false);
    setEditing(null);
  };
  const done = () => {
    close();
    load();
  };

  const columns: ResourceColumn<AIConfig>[] = [
    { key: "name", role: "name", title: t("ai.name"), dataIndex: "name", width: 180, render: (name: string) => <ClippedText value={name} /> },
    {
      key: "preset",
      title: t("ai.preset"),
      dataIndex: "preset",
      width: 180,
      render: (preset: string) => presetLabel(t, preset),
    },
    {
      key: "base_url",
      title: t("ai.baseUrl"),
      dataIndex: "base_url",
      width: 260,
      render: (baseURL: string) => <ClippedText value={baseURL} fallback="—" />,
    },
    {
      key: "model",
      title: t("ai.model"),
      dataIndex: "model",
      width: 200,
      render: (model: string) => <ClippedText value={model} fallback="—" />,
    },
    {
      key: "is_default",
      title: t("ai.default"),
      dataIndex: "is_default",
      width: 100,
      render: (isDefault: boolean) => (isDefault ? <Badge size="sm" status="success">{t("ai.default")}</Badge> : "—"),
    },
    {
      key: "action",
      role: "actions",
      width: 100,
      render: (_: unknown, c: AIConfig) => (
        <span className="inline-flex items-center gap-2">
          <TableAction icon="edit" label={t("common.edit")} onClick={() => setEditing(c)} />
          <ConfirmPopover
            destructive
            title={t("ai.deleteConfirm", { name: c.name })}
            confirmText={t("common.delete")}
            cancelText={t("common.cancel")}
            onConfirm={() => del(c.id)}
            trigger={
              <TableAction icon="delete" label={t("common.delete")} />
            }
          />
        </span>
      ),
    },
  ];

  return (
    <SettingsSection
      title={t("ai.service")}
      extra={
        <Button variant="primary" onClick={() => setAddOpen(true)}>
          {t("common.add")}
        </Button>
      }
    >
      <div className="flex flex-col gap-4">
        <Notice tone="info" title={t("ai.notice")} />
        {egressHost && <Notice tone="warning" title={t("ai.egressNotice", { host: egressHost })} />}
        <ResourceTable<AIConfig>
          tableId="ai-configs"
          rowKey="id"
          columns={columns}
          data={configs}
          embedded
          pagination={false}
          emptyDescription={t("ai.empty")}
        />
      </div>
      <AIConfigModal open={addOpen} onClose={close} onDone={done} />
      <AIConfigModal open={editing !== null} editing={editing ?? undefined} onClose={close} onDone={done} />
    </SettingsSection>
  );
}
