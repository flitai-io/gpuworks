import { useState } from "react";
import { Alert, Button, DatePicker, Form, Popconfirm, Select, Space, Switch, Table, Tag, Typography, message } from "antd";
import { DownloadOutlined } from "@ant-design/icons";
import dayjs, { type Dayjs } from "dayjs";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../api";
import { apiErrorText, productMessageText } from "../../apiError";
import { CheckStatusBadge } from "../../checkStatus";
import { useIsAdmin } from "../../components/useIsAdmin";
import { formatBytes } from "../../format";
import { nodeDisplayName } from "../../nodeDisplay";
import { diagnosticsBundleDownloadURL, type DiagnosticsBundle, type DiagnosticsBundleItem } from "../../diagnosticsApi";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { Checkbox } from "../../components/ui/checkbox";
import SettingsSection from "./SettingsSection";

const { Paragraph } = Typography;

// The windows offered besides a custom range, in hours.
const WINDOW_HOURS = [1, 6, 24];

function collectionWindow(choice: string, range: [Dayjs, Dayjs] | null) {
  const end = dayjs();
  const bounds = choice === "custom" ? range : [end.subtract(Number(choice), "hour"), end];
  return bounds && { from: bounds[0].toISOString().replace(/\.\d+Z$/, "Z"), to: bounds[1].toISOString().replace(/\.\d+Z$/, "Z") };
}

function when(iso?: string): string {
  return iso ? dayjs(iso).format("YYYY-MM-DD HH:mm:ss") : "—";
}

function stateColor(state: string) {
  return state === "ready" ? "success" : state === "running" ? "processing" : state === "failed" ? "error" : "default";
}

/**
 * DiagnosticsBundleCard collects the installation's logs, debug sessions and
 * the related records into one archive to download and send to support.
 */
export default function DiagnosticsBundleCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const bundles = usePolling(() => api.diagnosticsBundles(), 5000);
  const deployments = usePolling(() => api.deployments(), 60000);
  const nodes = usePolling(() => api.nodes(), 60000);
  const [windowChoice, setWindowChoice] = useState<string>("1");
  const [range, setRange] = useState<[Dayjs, Dayjs] | null>(null);
  const [deploymentIDs, setDeploymentIDs] = useState<number[]>([]);
  const [nodeUUIDs, setNodeUUIDs] = useState<string[]>([]);
  const [doctor, setDoctor] = useState(true);
  const [checkedScope, setCheckedScope] = useState("");
  const scopeKey = JSON.stringify([deploymentIDs, windowChoice, range]);
  const scope = usePolling(async () => {
    const bounds = collectionWindow(windowChoice, range);
    const result = bounds && deploymentIDs.length ? await api.diagnosticRequestScope(bounds.from, bounds.to) : null;
    return { key: scopeKey, available: deploymentIDs.some(id => result?.deployment_ids.includes(id)) };
  }, deploymentIDs.length ? 30000 : 0, [scopeKey]);
  const rawAvailable = !scope.error && scope.data?.key === scopeKey && scope.data.available;
  const rawConsent = rawAvailable && checkedScope === scopeKey;
  function clearConsent() {
    setCheckedScope("");
  }
  const [busy, setBusy] = useState(false);

  const limits = bundles.data?.limits;
  const silent = bundles.data?.unavailable_members ?? [];
  const clustered = (bundles.data?.bundles ?? []).some((b) => b.member);
  const running = (bundles.data?.bundles ?? []).some((b) => b.state === "running");

  const start = async () => {
    const bounds = collectionWindow(windowChoice, range);
    if (!bounds) {
      message.error(t("diagnostics.bundle.rangeRequired"));
      return;
    }
    setBusy(true);
    try {
      await api.startDiagnosticsBundle({
        ...bounds, deployment_ids: deploymentIDs, node_uuids: nodeUUIDs, doctor: doctor && nodeUUIDs.length > 0,
        include_request_bodies: !!rawConsent,
      });
      setDeploymentIDs([]);
      setNodeUUIDs([]);
      clearConsent();
      message.success(t("diagnostics.bundle.started"));
      await bundles.refresh();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy(false);
    }
  };

  const failure = (b: DiagnosticsBundle) => (b.code ? productMessageText(tCommon, { code: b.code, params: b.params, message: b.error ?? "" }) : b.error || "—");
  const itemNote = (item: DiagnosticsBundleItem) => item.code ? <>
    {productMessageText(tCommon, { code: item.code, params: item.params, message: item.message ?? "" })}
    {item.evidence && <>{" "}<Typography.Text code>{item.evidence}</Typography.Text></>}
  </> : null;

  return (
    <SettingsSection id="diagnostics-bundle" title={t("diagnostics.bundle.title")}>
      <Paragraph type="secondary">{t("diagnostics.bundle.description", { days: limits?.keep_days ?? 7 })}</Paragraph>
      {bundles.error && <Alert type="error" showIcon message={apiErrorText(tCommon, bundles.error)} style={{ marginBottom: 12 }} />}
      {silent.length > 0 && <div style={{ marginBottom: 12 }}><Notice tone="warning" title={t("diagnostics.bundle.unavailableMembers", { members: silent.join(", ") })} /></div>}
      <Form layout="vertical" disabled={!isAdmin}>
        <Space wrap size={16} align="start">
          <Form.Item label={t("diagnostics.bundle.window")}>
            <Select
              aria-label={t("diagnostics.bundle.window")}
              style={{ width: 180 }}
              value={windowChoice}
              onChange={choice => { setWindowChoice(choice); clearConsent(); }}
              options={[
                ...WINDOW_HOURS.map((h) => ({ value: String(h), label: t("diagnostics.bundle.lastHours", { count: h }) })),
                { value: "custom", label: t("diagnostics.bundle.custom") },
              ]}
            />
          </Form.Item>
          {windowChoice === "custom" && (
            <Form.Item label={t("diagnostics.bundle.range")}>
              <DatePicker.RangePicker showTime value={range} onChange={(v) => { setRange(v && v[0] && v[1] ? [v[0], v[1]] : null); clearConsent(); }} />
            </Form.Item>
          )}
        </Space>
        <Form.Item label={t("diagnostics.bundle.deployments")}>
          <Select
            mode="multiple"
            aria-label={t("diagnostics.bundle.deployments")}
            value={deploymentIDs}
            onChange={ids => { setDeploymentIDs(ids); clearConsent(); }}
            optionFilterProp="label"
            placeholder={t("diagnostics.bundle.deploymentsHelp")}
            options={(deployments.data?.items ?? []).map((d) => ({ value: d.id, label: d.name }))}
          />
        </Form.Item>
        <Form.Item label={<>{t("diagnostics.bundle.nodes")} <HelpTip content={t("diagnostics.bundle.nodesHelp", { max: limits?.max_nodes ?? 64 })} /></>}>
          <Select
            mode="multiple"
            aria-label={t("diagnostics.bundle.nodes")}
            value={nodeUUIDs}
            onChange={(uuids: string[]) => { setNodeUUIDs(uuids); clearConsent(); }}
            optionFilterProp="label"
            placeholder={t("diagnostics.bundle.nodePlaceholder")}
            options={(nodes.data?.items ?? []).map((n) => ({ value: n.uuid, label: nodeDisplayName(n) }))}
          />
        </Form.Item>
        <div className="mb-4 flex flex-wrap items-center gap-2">
          <Switch id="diagnostics-node-doctor" aria-label={t("diagnostics.bundle.doctor")} disabled={!isAdmin || !nodeUUIDs.length}
            checked={nodeUUIDs.length > 0 && doctor} onChange={setDoctor} />
          <label htmlFor="diagnostics-node-doctor">{t("diagnostics.bundle.doctor")}</label>
          <span className="text-fg-muted">{t(nodeUUIDs.length ? "diagnostics.bundle.doctorHelp" : "diagnostics.bundle.doctorNeedsNodes")}</span>
        </div>
        <div className="mb-4 rounded-md border-s-2 border-border bg-surface-base px-3 py-2 text-body text-fg-muted" aria-live="polite">
          <div className="mb-1 font-medium text-fg-default">{t("diagnostics.bundle.scopeTitle")} <HelpTip content={t("diagnostics.bundle.descriptionHelp")} /></div>
          {deploymentIDs.length === 0 && nodeUUIDs.length === 0 ? t("diagnostics.bundle.emptyScope") :
            <div>{t("diagnostics.bundle.platform")} {deploymentIDs.length > 0 && t("diagnostics.bundle.deploymentScope")} {nodeUUIDs.length > 0 && t(doctor ? "diagnostics.bundle.nodeDoctorScope" : "diagnostics.bundle.nodeScope")}</div>}
          <div>{t(nodeUUIDs.length ? "diagnostics.bundle.debugNodes" : "diagnostics.bundle.debugServer")}</div>
        </div>
        {scope.error && deploymentIDs.length > 0 && <Notice tone="danger" title={apiErrorText(tCommon, scope.error)} />}
        {rawAvailable && <div className="mb-4">
          <label className="inline-flex items-center gap-2">
            <Checkbox disabled={!isAdmin} checked={!!rawConsent} aria-label={t("diagnostics.bundle.includeRaw")} onCheckedChange={value => { setCheckedScope(value ? scopeKey : ""); }} />
            {t("diagnostics.bundle.includeRaw")}
          </label>
          <div className="text-label text-fg-muted">{t("diagnostics.bundle.rawHelp")}</div>
        </div>}
        <Popconfirm title={t("diagnostics.bundle.startConfirm")} onConfirm={start} disabled={!isAdmin || running}>
          <Button type="primary" loading={busy || running}>{running ? t("diagnostics.bundle.running") : t("diagnostics.bundle.start")}</Button>
        </Popconfirm>
      </Form>
      <Table<DiagnosticsBundle>
        style={{ marginTop: 16 }}
        size="small"
        rowKey="id"
        loading={bundles.loading && !bundles.data}
        dataSource={bundles.data?.bundles ?? []}
        locale={{ emptyText: t("diagnostics.bundle.empty") }}
        pagination={false}
        expandable={{
          expandedRowRender: (b) => b.items_omitted ? (
            <span>{t("diagnostics.bundle.itemsOmitted", { member: b.member })}</span>
          ) : (
            <Table<DiagnosticsBundleItem>
              size="small"
              rowKey="path"
              pagination={false}
              dataSource={b.items}
              columns={[
                { title: t("diagnostics.bundle.item"), dataIndex: "path" },
                { title: t("diagnostics.bundle.state"), render: (_, it) => <CheckStatusBadge status={it.status} /> },
                { title: t("diagnostics.bundle.size"), render: (_, it) => formatBytes(it.bytes) },
                { title: t("diagnostics.bundle.note"), render: (_, it) => itemNote(it) },
              ]}
            />
          ),
        }}
        columns={[
          { title: t("diagnostics.bundle.createdAt"), render: (_, b) => `${when(b.created_at)} · ${b.requested_by || "—"}` },
          { title: t("diagnostics.bundle.window"), render: (_, b) => `${when(b.from)} – ${when(b.to)}` },
          ...(clustered ? [{ title: t("diagnostics.bundle.member"), render: (_: unknown, b: DiagnosticsBundle) => b.member || "—" }] : []),
          { title: t("diagnostics.bundle.state"), render: (_, b) => <Tag color={stateColor(b.state)}>{t(`diagnostics.bundle.bundleState.${b.state}`)}</Tag> },
          { title: t("diagnostics.bundle.size"), render: (_, b) => (b.state === "ready" ? formatBytes(b.size_bytes) : failure(b)) },
          {
            title: "",
            render: (_, b) =>
              b.state === "ready" ? (
                <Button icon={<DownloadOutlined />} href={diagnosticsBundleDownloadURL(b.id)} aria-label={t("diagnostics.bundle.download")}>
                  {t("diagnostics.bundle.download")}
                </Button>
              ) : null,
          },
        ]}
      />
    </SettingsSection>
  );
}
