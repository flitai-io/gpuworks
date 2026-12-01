import { MoreOutlined, PlusOutlined } from "@ant-design/icons";
import { App, Button, Card, Dropdown, Input, Modal, Select, Space, Table, Tabs, Typography } from "antd";
import type { ColumnsType } from "antd/es/table";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate, useSearchParams } from "react-router-dom";
import { taskActions } from "../../api/endpoints/tasks";
import {
  isActive,
  useCatalogBenchmarks,
  useInfo,
  useInvalidateTasks,
  useModels,
  useTasks,
} from "../../api/hooks/queries";
import type { TaskAction, TaskActionsResponse, TaskStatus, TaskSummary } from "../../api/types";
import { useApiKeyPrompt } from "../../components/ApiKeyPrompt";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import {
  ConfirmDelete,
  EmptyState,
  PageHeader,
  PageSkeleton,
  ProgressBar,
  RelativeTime,
  ScoreText,
} from "../../components/misc";
import { StatusTag } from "../../components/StatusTag";
import { formatDuration } from "../../utils/format";
import { keyEndpointsOf, resumeWithKeys } from "../../utils/resume";
import { benchmarkLabel } from "../../utils/spec";
import { reportUrl, useTaskActions } from "./taskActions";

const TABS: { key: string; statuses: TaskStatus[] }[] = [
  { key: "all", statuses: [] },
  { key: "running", statuses: ["starting", "running", "stopping"] },
  { key: "queued", statuses: ["queued"] },
  { key: "interrupted", statuses: ["interrupted"] },
  { key: "completed", statuses: ["completed"] },
  { key: "failed", statuses: ["failed"] },
  { key: "stopped", statuses: ["stopped"] },
];

export default function TaskListPage() {
  const { t } = useTranslation();
  const { message, modal } = App.useApp();
  const navigate = useNavigate();
  const [sp, setSp] = useSearchParams();
  const info = useInfo();
  const models = useModels();
  const catalog = useCatalogBenchmarks({ include_all: true });
  const invalidate = useInvalidateTasks();
  const actions = useTaskActions();
  const [bulkPrompt, askKeys] = useApiKeyPrompt();
  const [selected, setSelected] = useState<string[]>([]);
  const [bulkBusy, setBulkBusy] = useState<TaskAction | null>(null);
  const [bulkResult, setBulkResult] = useState<TaskActionsResponse | null>(null);
  const [q, setQ] = useState(sp.get("q") ?? "");

  const statusParam = sp.get("status") ?? "";
  const tab = TABS.find((x) => x.statuses.join(",") === statusParam)?.key ?? (statusParam ? "custom" : "all");
  const page = Number(sp.get("page") ?? 1);
  const query = {
    status: statusParam ? (statusParam.split(",") as TaskStatus[]) : undefined,
    model: sp.get("model") ?? undefined,
    batch_id: sp.get("batch") ?? undefined,
    benchmark: sp.get("benchmark") ?? undefined,
    q: sp.get("q") ?? undefined,
    page,
    page_size: 20,
  };
  const tasks = useTasks(query);

  const update = (patch: Record<string, string | undefined>) => {
    const next = new URLSearchParams(sp);
    for (const [k, v] of Object.entries(patch)) {
      if (v) next.set(k, v);
      else next.delete(k);
    }
    if (!("page" in patch)) next.delete("page");
    setSp(next, { replace: true });
    setSelected([]);
  };

  const counts = tasks.data?.counts ?? {};
  const countOf = (sts: TaskStatus[]) =>
    sts.length
      ? sts.reduce((s, k) => s + (counts[k] ?? 0), 0)
      : Object.values(counts).reduce((s, n) => s + (n ?? 0), 0);

  const modelOptions = useMemo(
    () =>
      [...new Set(models.data?.groups.flatMap((g) => g.models.map((m) => m.model)) ?? [])].map((m) => ({
        value: m,
        label: m,
      })),
    [models.data],
  );

  const runBulk = async (action: TaskAction) => {
    setBulkBusy(action);
    try {
      const rows = (tasks.data?.items ?? []).filter((x) => selected.includes(x.task_id));
      const res =
        action === "resume"
          ? await resumeWithKeys(selected, askKeys, keyEndpointsOf(rows))
          : await taskActions(action, selected);
      if (!res) return;
      const failed = res.results.filter((r) => !r.ok);
      if (failed.length) setBulkResult(res);
      else message.success(t("tasks:bulk.done", { count: res.results.length }));
      setSelected([]);
    } catch (e) {
      message.error(errorText(e));
    } finally {
      setBulkBusy(null);
      invalidate();
    }
  };

  const rowMenu = (r: TaskSummary) => ({
    items: [
      { key: "rerun", label: t("tasks:action.rerun") },
      { key: "clone", label: t("tasks:action.clone") },
      ...(r.resumable ? [{ key: "resume", label: t("tasks:action.resume") }] : []),
      { key: "report", label: t("tasks:action.classicReport"), disabled: r.status !== "completed" },
      { type: "divider" as const },
      { key: "delete", label: t("common:action.delete"), danger: true, disabled: isActive(r.status) },
    ],
    onClick: ({ key }: { key: string }) => {
      if (key === "rerun") void actions.rerun(r);
      if (key === "clone") void actions.clone(r);
      if (key === "resume") void actions.resume(r);
      if (key === "report") window.open(reportUrl(r.task_id, info.data?.outputs_dir), "_blank", "noopener");
      if (key === "delete")
        modal.confirm({
          title: t("tasks:confirm.delete", { name: r.name }),
          okText: t("common:action.delete"),
          okButtonProps: { danger: true },
          cancelText: t("common:action.cancel"),
          onOk: () => actions.remove(r),
        });
    },
  });

  const columns: ColumnsType<TaskSummary> = [
    {
      title: t("tasks:col.name"),
      dataIndex: "name",
      render: (v: string, r) => (
        <Space direction="vertical" size={0}>
          <Link to={`/tasks/${r.task_id}`}>{v || r.task_id}</Link>
          <Space size={4}>
            <StatusTag status={r.status} />
            {r.needs_api_key ? <Typography.Text type="warning">{t("tasks:needsKey")}</Typography.Text> : null}
          </Space>
        </Space>
      ),
    },
    {
      title: t("tasks:col.model"),
      dataIndex: "model_label",
      render: (v: string) => <span style={{ wordBreak: "break-all" }}>{v}</span>,
    },
    {
      title: t("tasks:col.benchmarks"),
      dataIndex: "benchmark_refs",
      render: (v: string[]) => {
        const names = v.map((r) => benchmarkLabel(r, catalog.data?.items));
        return names.length > 2 ? `${names.slice(0, 2).join(", ")} +${names.length - 2}` : names.join(", ");
      },
    },
    {
      title: t("tasks:col.progressScore"),
      key: "p",
      render: (_v, r) =>
        r.status === "completed" ? (
          <ScoreText score={r.primary_score?.value} display={r.primary_score?.display} />
        ) : r.status === "queued" ? (
          <Typography.Text type="secondary">
            {r.queue_position ? t("tasks:queuePosition", { n: r.queue_position }) : "—"}
          </Typography.Text>
        ) : (
          <ProgressBar
            compact
            processed={r.progress.processed}
            total={r.progress.total}
            percent={r.progress.percent}
            status={r.status === "failed" ? "exception" : isActive(r.status) ? "active" : "normal"}
          />
        ),
    },
    { title: t("tasks:col.duration"), dataIndex: "duration_s", render: (v: number | null) => formatDuration(v) },
    { title: t("tasks:col.created"), dataIndex: "created_at", render: (v: string) => <RelativeTime iso={v} /> },
    {
      title: t("tasks:col.actions"),
      key: "actions",
      fixed: "right",
      render: (_v, r) => (
        <Space size={4}>
          {isActive(r.status) && r.status !== "stopping" ? (
            <Button size="small" onClick={() => void actions.stop(r)}>
              {t("tasks:action.stop")}
            </Button>
          ) : null}
          {r.status === "completed" ? (
            <>
              <Link to={`/tasks/${r.task_id}/results`}>{t("tasks:action.results")}</Link>
              <Link to={`/compare?tasks=${r.task_id}`}>{t("tasks:action.compare")}</Link>
            </>
          ) : null}
          {r.resumable ? (
            <Button size="small" onClick={() => void actions.resume(r)}>
              {t("tasks:action.resume")}
            </Button>
          ) : null}
          <Dropdown menu={rowMenu(r)} trigger={["click"]}>
            <Button
              size="small"
              type="text"
              icon={<MoreOutlined aria-hidden />}
              aria-label={t("tasks:action.more", { name: r.name })}
            />
          </Dropdown>
        </Space>
      ),
    },
  ];

  const selectedRows = (tasks.data?.items ?? []).filter((x) => selected.includes(x.task_id));
  const allCompleted = selectedRows.length >= 2 && selectedRows.every((x) => x.status === "completed");

  return (
    <>
      {actions.keyPrompt}
      {bulkPrompt}
      <PageHeader
        title={t("tasks:title")}
        extra={
          <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => navigate("/new")}>
            {t("nav:newEval")}
          </Button>
        }
      />
      <Card size="small">
        <Tabs
          activeKey={tab}
          onChange={(k) => update({ status: TABS.find((x) => x.key === k)?.statuses.join(",") || undefined })}
          items={TABS.map((x) => ({ key: x.key, label: `${t(`tasks:tab.${x.key}`)} ${countOf(x.statuses)}` }))}
        />
        <Space wrap style={{ marginBottom: 12 }}>
          <Input.Search
            allowClear
            aria-label={t("tasks:filter.search")}
            placeholder={t("tasks:filter.search")}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            onSearch={(v) => update({ q: v || undefined })}
            style={{ width: 220 }}
          />
          <Select
            allowClear
            showSearch
            aria-label={t("tasks:filter.model")}
            placeholder={t("tasks:filter.model")}
            style={{ width: 220 }}
            value={sp.get("model") ?? undefined}
            options={modelOptions}
            onChange={(v?: string) => update({ model: v })}
          />
          <Select
            allowClear
            showSearch
            aria-label={t("tasks:filter.benchmark")}
            placeholder={t("tasks:filter.benchmark")}
            style={{ width: 200 }}
            value={sp.get("benchmark") ?? undefined}
            optionFilterProp="label"
            options={(catalog.data?.items ?? []).map((b) => ({ value: b.ref, label: b.pretty_name || b.name }))}
            onChange={(v?: string) => update({ benchmark: v })}
          />
          <Input
            allowClear
            aria-label={t("tasks:filter.batch")}
            placeholder={t("tasks:filter.batch")}
            style={{ width: 230 }}
            defaultValue={sp.get("batch") ?? ""}
            onPressEnter={(e) => update({ batch: (e.target as HTMLInputElement).value || undefined })}
            onBlur={(e) => update({ batch: e.target.value || undefined })}
          />
        </Space>
        {selected.length ? (
          <Space wrap style={{ marginBottom: 12 }} role="toolbar" aria-label={t("tasks:bulk.label")}>
            <Typography.Text>{t("tasks:bulk.selected", { count: selected.length })}</Typography.Text>
            <Button size="small" loading={bulkBusy === "stop"} onClick={() => void runBulk("stop")}>
              {t("tasks:action.stop")}
            </Button>
            <Button size="small" loading={bulkBusy === "resume"} onClick={() => void runBulk("resume")}>
              {t("tasks:action.resume")}
            </Button>
            <ConfirmDelete
              title={t("tasks:confirm.bulkDelete", { count: selected.length })}
              onConfirm={() => runBulk("delete")}
            >
              <Button size="small" danger loading={bulkBusy === "delete"}>
                {t("common:action.delete")}
              </Button>
            </ConfirmDelete>
            <Button
              size="small"
              disabled={!allCompleted || selected.length > 8}
              onClick={() => navigate(`/compare?tasks=${selected.join(",")}`)}
            >
              {t("tasks:action.compare")}
            </Button>
          </Space>
        ) : null}
        {tasks.isLoading ? (
          <PageSkeleton />
        ) : tasks.isError ? (
          <ErrorAlert error={tasks.error} onRetry={() => void tasks.refetch()} />
        ) : !tasks.data?.items.length ? (
          <EmptyState
            title={countOf([]) ? t("tasks:empty.filtered") : t("tasks:empty.title")}
            description={countOf([]) ? undefined : t("tasks:empty.help")}
            action={
              countOf([]) ? (
                <Button onClick={() => setSp(new URLSearchParams(), { replace: true })}>
                  {t("tasks:empty.clear")}
                </Button>
              ) : (
                <Button type="primary" onClick={() => navigate("/new")}>
                  {t("nav:newEval")}
                </Button>
              )
            }
          />
        ) : (
          <Table<TaskSummary>
            rowKey="task_id"
            size="small"
            scroll={{ x: "max-content" }}
            dataSource={tasks.data.items}
            columns={columns}
            rowSelection={{ selectedRowKeys: selected, onChange: (keys) => setSelected(keys as string[]) }}
            pagination={{
              current: tasks.data.page,
              pageSize: tasks.data.page_size,
              total: tasks.data.total,
              showSizeChanger: false,
              showTotal: (total) => t("common:pagination.total", { total }),
              onChange: (p) => update({ page: String(p) }),
            }}
          />
        )}
      </Card>
      <Modal
        open={!!bulkResult}
        title={t("tasks:bulk.resultTitle")}
        onOk={() => setBulkResult(null)}
        onCancel={() => setBulkResult(null)}
        cancelButtonProps={{ style: { display: "none" } }}
      >
        <ul style={{ paddingInlineStart: 18 }}>
          {bulkResult?.results.map((r) => (
            <li key={r.task_id}>
              <Typography.Text code>{r.task_id}</Typography.Text>{" "}
              {r.ok ? t("tasks:bulk.ok") : <Typography.Text type="danger">{errorText(r.error)}</Typography.Text>}
            </li>
          ))}
        </ul>
      </Modal>
    </>
  );
}
