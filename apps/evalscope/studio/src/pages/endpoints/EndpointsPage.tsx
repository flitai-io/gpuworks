import { PlusOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import { App, Button, Card, Modal, Skeleton, Space, Table, Tag, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { deleteEndpoint, testEndpoint } from "../../api/endpoints/library";
import { qk, useEndpoints, useModels } from "../../api/hooks/queries";
import type { Endpoint } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ConfirmDelete, EmptyState, PageHeader, PageSkeleton, RelativeTime } from "../../components/misc";
import { EndpointDrawer } from "./EndpointDrawer";
import { EndpointTestPanel } from "./EndpointTest";
import { maskKey } from "./endpointForm";
import { ProxyRouteText } from "./ProxyFields";

function PlatformModels() {
  const { t } = useTranslation();
  const models = useModels();
  const group = models.data?.groups.find((g) => g.source === "platform");
  let body;
  if (models.isLoading) body = <Skeleton active paragraph={{ rows: 1 }} title={false} />;
  else if (models.isError) body = <ErrorAlert error={models.error} onRetry={() => void models.refetch()} compact />;
  else if (!group) body = <Typography.Text type="secondary">{t("endpoints:platform.notConfigured")}</Typography.Text>;
  else if (!group.ok && group.error) body = <ErrorAlert error={group.error} compact />;
  else if (!group.models.length)
    body = <Typography.Text type="secondary">{t("endpoints:platform.noModels")}</Typography.Text>;
  else
    body = (
      <ul aria-label={t("endpoints:platform.list")} style={{ listStyle: "none", margin: 0, padding: 0 }}>
        {group.models.map((m) => (
          <li key={m.model} style={{ display: "inline-block", marginInlineEnd: 8, marginBottom: 4 }}>
            <Tag style={{ margin: 0 }}>{m.model}</Tag>
          </li>
        ))}
      </ul>
    );
  return (
    <Card title={t("endpoints:platform.title")} size="small">
      <Space direction="vertical" size={8} style={{ width: "100%" }}>
        <Typography.Text type="secondary">{t("endpoints:platform.help")}</Typography.Text>
        {body}
      </Space>
    </Card>
  );
}

export default function EndpointsPage() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const endpoints = useEndpoints();
  const [drawer, setDrawer] = useState<{ endpoint: Endpoint | null } | null>(null);
  const [testing, setTesting] = useState<Endpoint | null>(null);

  const invalidate = () => {
    void qc.invalidateQueries({ queryKey: qk.endpoints });
    void qc.invalidateQueries({ queryKey: qk.models });
  };

  async function remove(ep: Endpoint) {
    try {
      await deleteEndpoint(ep.id);
      invalidate();
      message.success(t("endpoints:list.deleted", { name: ep.name }));
    } catch (e) {
      message.error(errorText(e));
    }
  }

  const columns: ColumnsType<Endpoint> = [
    {
      title: t("endpoints:list.name"),
      dataIndex: "name",
      render: (name: string) => <Typography.Text strong>{name}</Typography.Text>,
    },
    {
      title: t("endpoints:list.baseUrl"),
      dataIndex: "base_url",
      render: (u: string) => <Typography.Text code>{u}</Typography.Text>,
    },
    {
      title: t("endpoints:list.key"),
      dataIndex: "key_mode",
      render: (_m, ep) => (
        <Space size={6} wrap>
          <Tag>{t(`endpoints:keyMode.${ep.key_mode}`)}</Tag>
          {ep.key_mode === "saved" && ep.has_api_key ? (
            <Typography.Text type="secondary" code>
              {maskKey(ep.api_key_last4)}
            </Typography.Text>
          ) : null}
        </Space>
      ),
    },
    {
      title: t("endpoints:list.models"),
      render: (_v, ep) => {
        const c = ep.models_cache;
        if (!c || (!c.fetched_at && !c.error))
          return <Typography.Text type="secondary">{t("endpoints:list.notFetched")}</Typography.Text>;
        return (
          <Space size={6} wrap>
            <span>{t("endpoints:list.modelCount", { count: c.models.length })}</span>
            {c.error ? <Tag color="warning">{errorText(c.error)}</Tag> : null}
            <Typography.Text type="secondary">
              <RelativeTime iso={c.fetched_at} />
            </Typography.Text>
          </Space>
        );
      },
    },
    {
      title: t("proxy:label"),
      key: "proxy",
      render: (_v, ep) => (ep.proxy_route ? <ProxyRouteText route={ep.proxy_route} /> : null),
    },
    {
      title: t("endpoints:list.timeout"),
      dataIndex: "timeout",
      align: "right",
      render: (s: number) => t("endpoints:list.seconds", { value: s }),
    },
    {
      title: t("endpoints:list.actions"),
      key: "actions",
      render: (_v, ep) => (
        <Space size={0}>
          <Button
            type="link"
            size="small"
            aria-label={`${t("common:action.edit")} ${ep.name}`}
            onClick={() => setDrawer({ endpoint: ep })}
          >
            {t("common:action.edit")}
          </Button>
          <Button
            type="link"
            size="small"
            aria-label={`${t("endpoints:list.test")} ${ep.name}`}
            onClick={() => setTesting(ep)}
          >
            {t("endpoints:list.test")}
          </Button>
          <ConfirmDelete onConfirm={() => remove(ep)} title={t("endpoints:list.deleteConfirm", { name: ep.name })}>
            <Button type="link" size="small" danger aria-label={`${t("common:action.delete")} ${ep.name}`}>
              {t("common:action.delete")}
            </Button>
          </ConfirmDelete>
        </Space>
      ),
    },
  ];

  let list;
  if (endpoints.isLoading) list = <PageSkeleton rows={4} />;
  else if (endpoints.isError) list = <ErrorAlert error={endpoints.error} onRetry={() => void endpoints.refetch()} />;
  else if (!endpoints.data?.items.length)
    list = (
      <EmptyState
        title={t("endpoints:empty.title")}
        description={t("endpoints:empty.description")}
        action={
          <Button type="primary" onClick={() => setDrawer({ endpoint: null })}>
            {t("endpoints:empty.action")}
          </Button>
        }
      />
    );
  else
    list = (
      <Table<Endpoint>
        rowKey="id"
        size="middle"
        columns={columns}
        dataSource={endpoints.data.items}
        pagination={false}
        scroll={{ x: "max-content" }}
      />
    );

  return (
    <>
      <PageHeader
        title={t("endpoints:title")}
        extra={
          <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => setDrawer({ endpoint: null })}>
            {t("endpoints:add")}
          </Button>
        }
      />
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <PlatformModels />
        <Card title={t("endpoints:list.title")} size="small">
          {list}
        </Card>
      </Space>
      {drawer ? <EndpointDrawer endpoint={drawer.endpoint} onClose={() => setDrawer(null)} /> : null}
      <Modal
        open={!!testing}
        destroyOnHidden
        footer={null}
        width={560}
        title={t("endpoints:test.modalTitle", { name: testing?.name ?? "" })}
        onCancel={() => setTesting(null)}
      >
        {testing ? (
          <Space direction="vertical" size={8} style={{ width: "100%" }}>
            {testing.key_mode === "per_run" ? (
              <Typography.Text type="secondary">{t("endpoints:test.perRunNote")}</Typography.Text>
            ) : null}
            <EndpointTestPanel
              autoRun
              run={(opts) => testEndpoint(testing.id, opts)}
              modelHints={testing.models_cache?.models}
              onDone={invalidate}
            />
          </Space>
        ) : null}
      </Modal>
    </>
  );
}
