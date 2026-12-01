import { UploadOutlined } from "@ant-design/icons";
import { useQueryClient } from "@tanstack/react-query";
import {
  Alert,
  App,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Input,
  Progress,
  Space,
  Table,
  Tag,
  Typography,
  Upload,
} from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { importDatasetCache } from "../../api/endpoints/custom";
import { qk, useDatasetCache, useInfo } from "../../api/hooks/queries";
import type { DatasetCacheResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageSkeleton } from "../../components/misc";
import { OfflinePrepare, useUncachedSuiteBenchmarks } from "../../components/OfflinePrepare";
import { formatBytes } from "../../utils/format";

function offlineLabel(offline: DatasetCacheResponse["offline"]): "off" | "auto" | "on" {
  if (offline === "auto") return "auto";
  return offline ? "on" : "off";
}

function ImportForm({ importEnabled }: { importEnabled: boolean }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const qc = useQueryClient();
  const [file, setFile] = useState<File | null>(null);
  const [datasetId, setDatasetId] = useState("");
  const [revision, setRevision] = useState("");
  const [replace, setReplace] = useState(false);
  const [progress, setProgress] = useState<number | null>(null);
  const [error, setError] = useState<unknown>(null);

  if (!importEnabled) return <Alert type="info" showIcon message={t("datasets:cache.importDisabled")} />;

  async function submit() {
    if (!file) return;
    setError(null);
    setProgress(0);
    try {
      const res = await importDatasetCache(
        file,
        { dataset_id: datasetId.trim(), revision: revision.trim(), replace },
        setProgress,
      );
      // The answer carries the cache listing after the import (see README.md), not the listing itself.
      qc.setQueryData(qk.datasetCache, res.cache);
      void qc.invalidateQueries({ queryKey: ["catalog"] });
      message.success(
        res.imported.length
          ? t("datasets:cache.importedIds", { ids: res.imported.join(", "), files: res.files })
          : t("datasets:cache.imported"),
      );
      setFile(null);
      setDatasetId("");
      setRevision("");
      setReplace(false);
    } catch (e) {
      setError(e);
    } finally {
      setProgress(null);
    }
  }

  return (
    <Space direction="vertical" size={8} style={{ width: "100%" }}>
      <Typography.Text strong>{t("datasets:cache.import.title")}</Typography.Text>
      <div>
        <Upload
          accept=".zip,.tar.gz,.tgz,.tar"
          maxCount={1}
          showUploadList={false}
          beforeUpload={(f) => {
            setFile(f);
            return Upload.LIST_IGNORE;
          }}
        >
          <Button icon={<UploadOutlined aria-hidden />}>{t("datasets:cache.import.pick")}</Button>
        </Upload>
        {file ? <Typography.Text style={{ marginInlineStart: 8 }}>{file.name}</Typography.Text> : null}
      </div>
      <label htmlFor="cache-dataset-id">{t("datasets:cache.import.datasetId")}</label>
      <Input
        id="cache-dataset-id"
        value={datasetId}
        onChange={(e) => setDatasetId(e.target.value)}
        placeholder="AI-ModelScope/gsm8k"
        onPressEnter={() => void submit()}
      />
      <label htmlFor="cache-revision">{t("datasets:cache.import.revision")}</label>
      <Input
        id="cache-revision"
        value={revision}
        onChange={(e) => setRevision(e.target.value)}
        placeholder="master"
        disabled={!datasetId.trim()}
        onPressEnter={() => void submit()}
      />
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {datasetId.trim() ? t("datasets:cache.import.helpLocalDir") : t("datasets:cache.import.helpBundle")}
      </Typography.Text>
      <Checkbox checked={replace} onChange={(e) => setReplace(e.target.checked)} disabled={!datasetId.trim()}>
        {t("datasets:cache.import.replace")}
      </Checkbox>
      {progress !== null ? (
        <Progress percent={progress} size="small" aria-label={t("datasets:cache.import.progress")} />
      ) : null}
      {error ? <ErrorAlert error={error} compact /> : null}
      <Button type="primary" disabled={!file} loading={progress !== null} onClick={() => void submit()}>
        {t("datasets:cache.import.submit")}
      </Button>
    </Space>
  );
}

function PrepareSection() {
  const { t } = useTranslation();
  const defaults = useUncachedSuiteBenchmarks();
  const [text, setText] = useState<string | null>(null);
  const value = text ?? defaults.join(" ");
  const names = value.split(/[\s,]+/).filter(Boolean);
  return (
    <div style={{ marginTop: 16 }}>
      <Typography.Text strong>{t("datasets:cache.prepare.title")}</Typography.Text>
      <Typography.Paragraph type="secondary" style={{ margin: "4px 0 8px", fontSize: 12 }}>
        {t("datasets:offlinePrepare.intro")}
      </Typography.Paragraph>
      <label htmlFor="cache-prepare-benchmarks" style={{ fontSize: 12 }}>
        {t("datasets:cache.prepare.benchmarks")}
      </label>
      <Input
        id="cache-prepare-benchmarks"
        value={value}
        onChange={(e) => setText(e.target.value)}
        placeholder={t("datasets:cache.prepare.placeholder")}
        style={{ margin: "4px 0" }}
      />
      {text === null && defaults.length ? (
        <Typography.Paragraph type="secondary" style={{ margin: "0 0 8px", fontSize: 12 }}>
          {t("datasets:cache.prepare.defaultHint")}
        </Typography.Paragraph>
      ) : null}
      <OfflinePrepare benchmarks={names} compact />
    </div>
  );
}

export function DatasetCacheCard() {
  const { t } = useTranslation();
  const q = useDatasetCache();
  const info = useInfo();
  const seedFailed = info.data?.offline.seed_failed ?? [];

  let body;
  if (q.isLoading) body = <PageSkeleton rows={4} />;
  else if (q.error) body = <ErrorAlert error={q.error} onRetry={() => void q.refetch()} compact />;
  else if (q.data) {
    const c = q.data;
    const mode = offlineLabel(c.offline);
    body = (
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <Descriptions size="small" column={1}>
          <Descriptions.Item label={t("datasets:cache.dir")}>
            <Typography.Text code copyable={false} style={{ wordBreak: "break-all" }}>
              {c.cache_dir}
            </Typography.Text>
          </Descriptions.Item>
          <Descriptions.Item label={t("datasets:cache.offline")}>
            <Tag color={mode === "off" ? "default" : "processing"}>{t(`datasets:cache.offlineMode.${mode}`)}</Tag>
          </Descriptions.Item>
        </Descriptions>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {t(`datasets:cache.offlineHelp.${mode}`)}
        </Typography.Text>
        <Table<DatasetCacheResponse["entries"][number]>
          size="small"
          rowKey={(e) => `${e.dataset_id}:${e.kind}:${e.path}`}
          pagination={c.entries.length > 8 ? { pageSize: 8, size: "small" } : false}
          scroll={{ x: "max-content" }}
          dataSource={c.entries}
          locale={{ emptyText: t("datasets:cache.noEntries") }}
          aria-label={t("datasets:cache.entries")}
          columns={[
            { title: t("datasets:cache.col.datasetId"), dataIndex: "dataset_id" },
            {
              title: t("datasets:cache.col.kind"),
              dataIndex: "kind",
              render: (v: string) => (
                <Tag>{v === "processed" ? t("datasets:cache.kind.processed") : t("datasets:cache.kind.snapshot")}</Tag>
              ),
            },
            { title: t("datasets:cache.col.size"), dataIndex: "size_bytes", render: (v: number) => formatBytes(v) },
          ]}
        />
        <ImportForm importEnabled={c.import_enabled} />
      </Space>
    );
  }

  return (
    <Card size="small" title={t("datasets:cache.title")}>
      {seedFailed.length ? (
        <Alert
          type="warning"
          showIcon
          style={{ marginTop: 12 }}
          message={t("datasets:cache.seedFailed", { items: seedFailed.join(", ") })}
        />
      ) : null}
      {body}
      <PrepareSection />
    </Card>
  );
}
