import { InboxOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Progress, Space, Table, Tag, Typography, Upload } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { benchmarkFileUrl, uploadBenchmarkFiles } from "../../api/endpoints/custom";
import type { CustomBenchmark, LegacyDataset, UploadColumn, UploadResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { formatBytes, truncate } from "../../utils/format";
import { ACCEPT } from "./model";

export function ColumnTable({ columns, totalRows }: { columns: UploadColumn[]; totalRows: number }) {
  const { t } = useTranslation();
  return (
    <Table<UploadColumn>
      size="small"
      rowKey="name"
      pagination={columns.length > 12 ? { pageSize: 12, size: "small" } : false}
      scroll={{ x: "max-content" }}
      dataSource={columns}
      aria-label={t("benchmark:files.columns.title")}
      columns={[
        { title: t("benchmark:files.columns.name"), dataIndex: "name", render: (v: string) => <code>{v}</code> },
        {
          title: t("benchmark:files.columns.types"),
          dataIndex: "types",
          render: (v: string[]) => v.map((x) => <Tag key={x}>{x}</Tag>),
        },
        {
          title: t("benchmark:files.columns.nonEmpty"),
          dataIndex: "non_empty",
          render: (v: number) => (
            <span style={{ fontVariantNumeric: "tabular-nums" }}>
              {v}
              {totalRows ? ` / ${totalRows}` : ""}
            </span>
          ),
        },
        {
          title: t("benchmark:files.columns.examples"),
          dataIndex: "examples",
          render: (v: string[]) => (
            <Typography.Text type="secondary">{v.map((x) => truncate(x, 48)).join("  ·  ")}</Typography.Text>
          ),
        },
        {
          title: t("benchmark:files.columns.distinct"),
          dataIndex: "distinct",
          render: (v: number | undefined) => v ?? "—",
        },
      ]}
    />
  );
}

type Props = {
  bench?: CustomBenchmark;
  upload: UploadResponse | null;
  removed: string[];
  onToggleRemove: (name: string) => void;
  onUploaded: (up: UploadResponse) => void;
  legacy?: LegacyDataset | null;
  legacyName?: string | null;
};

export function StepFiles({ bench, upload, removed, onToggleRemove, onUploaded, legacy, legacyName }: Props) {
  const { t } = useTranslation();
  const [progress, setProgress] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);

  async function doUpload(files: File[]) {
    setError(null);
    setProgress(0);
    try {
      const up = await uploadBenchmarkFiles(files, setProgress);
      onUploaded(up);
    } catch (e) {
      setError(e);
    } finally {
      setProgress(null);
    }
  }

  const totalRows = upload?.files.reduce((n, f) => n + f.rows, 0) ?? 0;
  const fileErrors = upload?.files.flatMap((f) => f.errors) ?? [];

  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {legacyName ? (
        <Alert
          type="info"
          showIcon
          message={t("benchmark:files.legacy.title", { name: legacyName })}
          description={
            <>
              <div>
                {t("benchmark:files.legacy.body", {
                  path: legacy?.local_path ?? t("benchmark:files.legacy.unknownPath"),
                })}
              </div>
              {legacy?.files.length ? (
                <div>
                  {t("benchmark:files.legacy.files")}
                  {legacy.files.map((f) => (
                    <Tag key={f.name} style={{ marginInlineStart: 4 }}>
                      {f.name}
                    </Tag>
                  ))}
                </div>
              ) : null}
            </>
          }
        />
      ) : null}

      {bench ? (
        <Card size="small" title={t("benchmark:files.existing.title")}>
          <Table<CustomBenchmark["files"][number]>
            size="small"
            rowKey="name"
            pagination={false}
            scroll={{ x: "max-content" }}
            dataSource={bench.files}
            columns={[
              {
                title: t("benchmark:files.existing.name"),
                dataIndex: "name",
                render: (v: string) =>
                  removed.includes(v) ? (
                    <Typography.Text delete type="secondary">
                      {v}
                    </Typography.Text>
                  ) : (
                    v
                  ),
              },
              {
                title: t("benchmark:files.existing.format"),
                dataIndex: "format",
                render: (v: string) => <Tag>{v}</Tag>,
              },
              { title: t("benchmark:files.existing.rows"), dataIndex: "rows" },
              {
                title: t("benchmark:files.existing.size"),
                dataIndex: "size_bytes",
                render: (v: number) => formatBytes(v),
              },
              {
                title: t("benchmark:files.existing.actions"),
                key: "actions",
                render: (_: unknown, f) => (
                  <Space>
                    <a href={benchmarkFileUrl(bench.name, f.name)} download={f.name}>
                      {t("common:action.download")}
                    </a>
                    <Button
                      type="link"
                      size="small"
                      danger={!removed.includes(f.name)}
                      style={{ padding: 0 }}
                      aria-label={
                        removed.includes(f.name)
                          ? t("benchmark:files.existing.undoRemove", { name: f.name })
                          : t("benchmark:files.existing.markRemove", { name: f.name })
                      }
                      onClick={() => onToggleRemove(f.name)}
                    >
                      {removed.includes(f.name)
                        ? t("benchmark:files.existing.undo")
                        : t("benchmark:files.existing.remove")}
                    </Button>
                  </Space>
                ),
              },
            ]}
          />
          {removed.length ? (
            <Alert
              style={{ marginTop: 8 }}
              type="warning"
              showIcon
              message={t("benchmark:files.existing.removeHint")}
            />
          ) : null}
          {bench.columns?.length ? (
            <div style={{ marginTop: 12 }}>
              <Typography.Text strong>{t("benchmark:files.existing.columnsTitle")}</Typography.Text>
              <ColumnTable columns={bench.columns} totalRows={bench.files.reduce((n, f) => n + f.rows, 0)} />
            </div>
          ) : null}
        </Card>
      ) : null}

      <Upload.Dragger
        multiple
        accept={ACCEPT}
        showUploadList={false}
        disabled={progress !== null}
        aria-label={t("benchmark:files.dropAria")}
        beforeUpload={(file, list) => {
          if (file === list[list.length - 1]) void doUpload(list as File[]);
          return Upload.LIST_IGNORE;
        }}
      >
        <p className="ant-upload-drag-icon">
          <InboxOutlined aria-hidden />
        </p>
        <p className="ant-upload-text">{bench ? t("benchmark:files.dropAppend") : t("benchmark:files.dropTitle")}</p>
        <p className="ant-upload-hint">{t("benchmark:files.dropHint")}</p>
      </Upload.Dragger>

      {progress !== null ? (
        <div role="status" aria-label={t("benchmark:files.uploading")}>
          <Typography.Text type="secondary">{t("benchmark:files.uploading")}</Typography.Text>
          <Progress percent={progress} size="small" />
        </div>
      ) : null}
      {error ? <ErrorAlert error={error} compact /> : null}

      {upload ? (
        <Card size="small" title={t("benchmark:files.uploaded.title", { count: upload.files.length, rows: totalRows })}>
          <Table<UploadResponse["files"][number]>
            size="small"
            rowKey="name"
            pagination={false}
            scroll={{ x: "max-content" }}
            dataSource={upload.files}
            columns={[
              { title: t("benchmark:files.existing.name"), dataIndex: "name" },
              {
                title: t("benchmark:files.existing.format"),
                dataIndex: "format",
                render: (v: string) => <Tag>{v}</Tag>,
              },
              { title: t("benchmark:files.existing.rows"), dataIndex: "rows" },
              {
                title: t("benchmark:files.existing.size"),
                dataIndex: "size_bytes",
                render: (v: number) => formatBytes(v),
              },
              {
                title: t("benchmark:files.uploaded.errors"),
                dataIndex: "errors",
                render: (v: unknown[]) =>
                  v.length ? (
                    <Tag color="error">{t("benchmark:files.uploaded.errorCount", { count: v.length })}</Tag>
                  ) : (
                    <Tag color="success">{t("benchmark:files.uploaded.clean")}</Tag>
                  ),
              },
            ]}
          />
          {fileErrors.length ? (
            <Alert
              style={{ marginTop: 8 }}
              type="warning"
              showIcon
              message={t("benchmark:files.uploaded.errorsTitle", { count: fileErrors.length })}
              description={
                <ul style={{ margin: 0, paddingInlineStart: 18 }}>
                  {fileErrors.slice(0, 8).map((e, i) => (
                    <li key={i}>
                      {e.file ? <code>{e.file}</code> : null}{" "}
                      {t("benchmark:preview.rowError", { line: e.line ?? 0, message: e.message })}
                    </li>
                  ))}
                </ul>
              }
            />
          ) : null}
          <div style={{ marginTop: 12 }}>
            <Typography.Text strong>{t("benchmark:files.columns.title")}</Typography.Text>
            <ColumnTable columns={upload.columns} totalRows={totalRows} />
          </div>
        </Card>
      ) : null}
    </Space>
  );
}
