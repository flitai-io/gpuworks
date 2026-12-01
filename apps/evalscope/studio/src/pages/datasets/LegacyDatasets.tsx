import { UploadOutlined } from "@ant-design/icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Drawer,
  Form,
  Input,
  Modal,
  Progress,
  Select,
  Space,
  Table,
  Tag,
  Typography,
  Upload,
} from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { StudioApiError } from "../../api/client";
import { deleteLegacyDataset, previewLegacyDataset, uploadLegacyDataset } from "../../api/endpoints/custom";
import { qk, useLegacyDatasets } from "../../api/hooks/queries";
import type { LegacyDataset } from "../../api/types";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { ConfirmDelete, EmptyState, JsonView, PageSkeleton, RelativeTime } from "../../components/misc";
import { truncate } from "../../utils/format";

const ACCEPT = ".jsonl,.csv,.zip,.tar.gz,.tgz,.tar";
const NAME_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;

type FormValues = { type: "general_mcq" | "general_qa"; name: string; subset?: string; replace?: boolean };

function UploadDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const [form] = Form.useForm<FormValues>();
  const [file, setFile] = useState<File | null>(null);
  const [fileMissing, setFileMissing] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [error, setError] = useState<StudioApiError | null>(null);
  const type = Form.useWatch("type", form) ?? "general_qa";

  function close() {
    form.resetFields();
    setFile(null);
    setError(null);
    setFileMissing(false);
    onClose();
  }

  async function submit(v: FormValues) {
    if (!file) {
      setFileMissing(true);
      return;
    }
    setError(null);
    setProgress(0);
    try {
      await uploadLegacyDataset(
        [file],
        { type: v.type, name: v.name, subset: v.subset?.trim(), replace: v.replace },
        setProgress,
      );
      message.success(t("datasets:legacy.upload.done", { name: v.name }));
      void qc.invalidateQueries({ queryKey: qk.legacyDatasets });
      close();
    } catch (e) {
      setError(
        e instanceof StudioApiError ? e : new StudioApiError({ code: "studio.unknown", status: 0, message: String(e) }),
      );
    } finally {
      setProgress(null);
    }
  }

  return (
    <Modal
      open={open}
      title={t("datasets:legacy.upload.title")}
      onCancel={close}
      onOk={() => form.submit()}
      okText={t("common:action.upload")}
      cancelText={t("common:action.cancel")}
      okButtonProps={{ loading: progress !== null }}
      destroyOnClose
      maskClosable={false}
    >
      <Form<FormValues>
        form={form}
        layout="vertical"
        initialValues={{ type: "general_qa", replace: false }}
        onFinish={(v) => void submit(v)}
        onValuesChange={() => setError(null)}
      >
        <Form.Item name="type" label={t("datasets:legacy.upload.type")} rules={[{ required: true }]}>
          <Select
            options={[
              { value: "general_qa", label: t("datasets:legacy.type.general_qa") },
              { value: "general_mcq", label: t("datasets:legacy.type.general_mcq") },
            ]}
          />
        </Form.Item>
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message={
            type === "general_mcq" ? t("datasets:legacy.upload.formatMcq") : t("datasets:legacy.upload.formatQa")
          }
        />
        <Form.Item
          name="name"
          label={t("datasets:legacy.upload.name")}
          extra={t("datasets:legacy.upload.nameHelp")}
          rules={[
            { required: true, message: t("datasets:legacy.upload.nameRequired") },
            { pattern: NAME_PATTERN, message: t("datasets:legacy.upload.nameInvalid") },
          ]}
        >
          <Input maxLength={64} onPressEnter={() => form.submit()} />
        </Form.Item>
        <Form.Item
          label={t("datasets:legacy.upload.file")}
          required
          validateStatus={fileMissing ? "error" : undefined}
          help={fileMissing ? t("datasets:legacy.upload.fileRequired") : t("datasets:legacy.upload.fileHelp")}
        >
          <Upload
            accept={ACCEPT}
            maxCount={1}
            showUploadList={false}
            beforeUpload={(f) => {
              setFile(f);
              setFileMissing(false);
              setError(null);
              return Upload.LIST_IGNORE;
            }}
          >
            <Button icon={<UploadOutlined aria-hidden />}>{t("datasets:legacy.upload.pick")}</Button>
          </Upload>
          {file ? <Typography.Text style={{ marginInlineStart: 8 }}>{file.name}</Typography.Text> : null}
        </Form.Item>
        <Form.Item
          name="subset"
          label={t("datasets:legacy.upload.subset")}
          extra={t("datasets:legacy.upload.subsetHelp")}
        >
          <Input onPressEnter={() => form.submit()} />
        </Form.Item>
        <Form.Item name="replace" valuePropName="checked">
          <Checkbox>{t("datasets:legacy.upload.replace")}</Checkbox>
        </Form.Item>
        {progress !== null ? (
          <Progress percent={progress} size="small" aria-label={t("datasets:legacy.upload.progress")} />
        ) : null}
        {error ? (
          <Alert
            type="error"
            showIcon
            role="alert"
            message={errorText(error)}
            description={
              error.details.length ? (
                <ul style={{ margin: 0, paddingInlineStart: 18 }} aria-label={t("datasets:legacy.upload.rowErrors")}>
                  {error.details.slice(0, 10).map((d, i) => (
                    <li key={i}>
                      {d.file ? <code>{d.file}</code> : null}{" "}
                      {d.line != null
                        ? t("datasets:legacy.upload.rowError", { line: d.line, message: d.message })
                        : d.message}
                    </li>
                  ))}
                  {error.details.length > 10 ? (
                    <li>{t("datasets:legacy.upload.moreErrors", { count: error.details.length - 10 })}</li>
                  ) : null}
                </ul>
              ) : undefined
            }
          />
        ) : null}
      </Form>
    </Modal>
  );
}

const PREVIEW_ROWS = 20;

function PreviewDrawer({ dataset, onClose }: { dataset: LegacyDataset | null; onClose: () => void }) {
  const { t } = useTranslation();
  const [subset, setSubset] = useState<string | undefined>(undefined);
  const q = useQuery({
    queryKey: ["legacy", "preview", dataset?.name, subset],
    queryFn: () => previewLegacyDataset(dataset!.name, subset, PREVIEW_ROWS),
    enabled: !!dataset,
    retry: false,
  });
  const rows = Array.isArray(q.data?.rows) ? q.data.rows : null;
  const cols = rows ? [...new Set(rows.flatMap((r) => Object.keys(r)))] : [];
  const cell = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));
  return (
    <Drawer
      open={!!dataset}
      onClose={onClose}
      width={720}
      title={t("datasets:legacy.preview.title", { name: dataset?.name ?? "" })}
      destroyOnClose
    >
      {(dataset?.subsets.length ?? 0) > 1 ? (
        <Space style={{ marginBottom: 12 }}>
          <Typography.Text>{t("datasets:legacy.preview.subset")}</Typography.Text>
          <Select
            aria-label={t("datasets:legacy.preview.subset")}
            style={{ minWidth: 200 }}
            value={subset ?? q.data?.subset ?? dataset?.subsets[0]}
            options={(dataset?.subsets ?? []).map((s) => ({ value: s, label: s }))}
            onChange={(v: string) => setSubset(v)}
          />
        </Space>
      ) : null}
      {q.isLoading ? <PageSkeleton rows={4} /> : null}
      {q.error ? <ErrorAlert error={q.error} onRetry={() => void q.refetch()} /> : null}
      {q.data && rows ? (
        <Typography.Paragraph type="secondary">
          {t("datasets:legacy.preview.caption", {
            subset: q.data.subset,
            file: q.data.file,
            shown: rows.length,
            total: q.data.total,
          })}
        </Typography.Paragraph>
      ) : null}
      {rows ? (
        <Table
          size="small"
          rowKey={(_, i) => String(i)}
          pagination={false}
          scroll={{ x: "max-content" }}
          dataSource={rows}
          locale={{ emptyText: t("datasets:legacy.preview.empty") }}
          columns={cols.map((c) => ({
            title: c,
            dataIndex: c,
            render: (v: unknown) => truncate(v == null ? "" : cell(v), 120),
          }))}
        />
      ) : q.data ? (
        <JsonView value={q.data} />
      ) : null}
    </Drawer>
  );
}

export function LegacyDatasets() {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const q = useLegacyDatasets();
  const [uploadOpen, setUploadOpen] = useState(false);
  const [preview, setPreview] = useState<LegacyDataset | null>(null);

  async function remove(name: string) {
    try {
      await deleteLegacyDataset(name);
      message.success(t("datasets:legacy.deleted", { name }));
      void qc.invalidateQueries({ queryKey: qk.legacyDatasets });
    } catch (e) {
      message.error(errorText(e));
    }
  }

  const header = (
    <div style={{ display: "flex", justifyContent: "space-between", gap: 12, flexWrap: "wrap", marginBottom: 12 }}>
      <Typography.Text type="secondary" style={{ maxWidth: 720 }}>
        {t("datasets:legacy.intro")}
        {q.data ? <code style={{ marginInlineStart: 6 }}>{q.data.root}</code> : null}
      </Typography.Text>
      <Button type="primary" icon={<UploadOutlined aria-hidden />} onClick={() => setUploadOpen(true)}>
        {t("datasets:legacy.upload.open")}
      </Button>
    </div>
  );

  let body;
  if (q.isLoading) body = <PageSkeleton />;
  else if (q.error) body = <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  else if (!q.data?.datasets.length)
    body = (
      <Card>
        <EmptyState title={t("datasets:legacy.empty.title")} description={t("datasets:legacy.empty.description")} />
      </Card>
    );
  else
    body = (
      <Card styles={{ body: { padding: 0 } }}>
        <Table<LegacyDataset>
          rowKey="name"
          size="middle"
          scroll={{ x: "max-content" }}
          pagination={q.data.datasets.length > 10 ? { pageSize: 10 } : false}
          dataSource={q.data.datasets}
          columns={[
            {
              title: t("datasets:legacy.col.name"),
              dataIndex: "name",
              render: (v: string) => <Typography.Text strong>{v}</Typography.Text>,
            },
            {
              title: t("datasets:legacy.col.type"),
              dataIndex: "type",
              render: (v: LegacyDataset["type"]) => <Tag>{t(`datasets:legacy.type.${v}`)}</Tag>,
            },
            { title: t("datasets:legacy.col.subsets"), dataIndex: "subsets", render: (v: string[]) => v.join(", ") },
            { title: t("datasets:legacy.col.samples"), dataIndex: "sample_count" },
            {
              title: t("datasets:legacy.col.validity"),
              key: "validity",
              render: (_: unknown, d) =>
                d.valid ? (
                  <Tag color="success">{t("datasets:legacy.valid")}</Tag>
                ) : (
                  <Tag color="error">{t("datasets:legacy.invalid", { count: d.error_count })}</Tag>
                ),
            },
            {
              title: t("datasets:legacy.col.updated"),
              dataIndex: "updated_at",
              render: (v: string) => <RelativeTime iso={v} />,
            },
            {
              title: t("datasets:legacy.col.actions"),
              key: "actions",
              render: (_: unknown, d) => (
                <Space size={4} wrap>
                  <Button
                    type="link"
                    size="small"
                    onClick={() => setPreview(d)}
                    aria-label={t("datasets:legacy.previewAria", { name: d.name })}
                  >
                    {t("datasets:legacy.preview.open")}
                  </Button>
                  <Link
                    to={`/datasets/benchmarks/new?legacy=${encodeURIComponent(d.name)}`}
                    aria-label={t("datasets:legacy.convertAria", { name: d.name })}
                  >
                    {t("datasets:legacy.convert")}
                  </Link>
                  <ConfirmDelete onConfirm={() => remove(d.name)}>
                    <Button
                      type="link"
                      danger
                      size="small"
                      aria-label={t("datasets:legacy.deleteAria", { name: d.name })}
                    >
                      {t("common:action.delete")}
                    </Button>
                  </ConfirmDelete>
                </Space>
              ),
            },
          ]}
          expandable={{
            rowExpandable: (d) => d.errors.length > 0,
            expandedRowRender: (d) => (
              <ul style={{ margin: 0, paddingInlineStart: 18 }}>
                {d.errors.map((e, i) => (
                  <li key={i}>
                    <code>{e.file}</code>{" "}
                    {t("datasets:legacy.upload.rowError", { line: e.line ?? 0, message: e.message })}
                  </li>
                ))}
              </ul>
            ),
          }}
        />
      </Card>
    );

  return (
    <div>
      {header}
      {body}
      <UploadDialog open={uploadOpen} onClose={() => setUploadOpen(false)} />
      <PreviewDrawer key={preview?.name ?? ""} dataset={preview} onClose={() => setPreview(null)} />
    </div>
  );
}
