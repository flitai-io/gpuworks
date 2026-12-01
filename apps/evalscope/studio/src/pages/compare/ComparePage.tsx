import { DownloadOutlined } from "@ant-design/icons";
import { Alert, Button, Card, Space } from "antd";
import { useCallback, useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { compareExportUrl } from "../../api/endpoints/tasks";
import { useCompare } from "../../api/hooks/queries";
import { ErrorAlert, errorText } from "../../components/ErrorAlert";
import { EmptyState, PageHeader, PageSkeleton } from "../../components/misc";
import { CompareChart } from "./CompareChart";
import { CompareMatrix, commonRows } from "./CompareMatrix";
import { CompareSamples } from "./CompareSamples";
import { MIN_TASKS, TaskMultiPicker } from "./TaskMultiPicker";

function CompareBody({
  ids,
  benchmark,
  onBenchmark,
}: {
  ids: string[];
  benchmark: string | null;
  onBenchmark: (ref: string) => void;
}) {
  const { t } = useTranslation();
  const q = useCompare(ids);
  if (q.isLoading) return <PageSkeleton rows={8} />;
  if (q.isError) return <ErrorAlert error={q.error} onRetry={() => void q.refetch()} />;
  const data = q.data;
  if (!data) return null;
  // The backend reports "no common benchmark" itself as a warning; show it once.
  const noCommon = data.rows.length > 0 && commonRows(data).length === 0;
  const hasServerNoCommon = data.warnings.some((w) => w.code === "result.no_common_benchmark");
  return (
    <Space direction="vertical" size={16} style={{ width: "100%" }}>
      {data.warnings.map((w, i) => (
        <Alert key={`${w.code}-${i}`} type="warning" showIcon message={errorText(w)} />
      ))}
      {noCommon && !hasServerNoCommon ? <Alert type="warning" showIcon message={t("compare:matrix.noCommon")} /> : null}
      <Card title={t("compare:matrix.title")} size="small">
        {data.rows.length ? (
          <CompareMatrix data={data} />
        ) : (
          <EmptyState title={t("compare:matrix.noCommon")} description={t("compare:matrix.noRows")} />
        )}
      </Card>
      {data.rows.length ? (
        <Card title={t("compare:chart.title")} size="small">
          <CompareChart data={data} />
        </Card>
      ) : null}
      <Card title={t("compare:samples.title")} size="small">
        <CompareSamples ids={ids} data={data} benchmark={benchmark} onBenchmark={onBenchmark} />
      </Card>
    </Space>
  );
}

export default function ComparePage() {
  const { t } = useTranslation();
  const [sp, setSp] = useSearchParams();
  const tasksParam = sp.get("tasks") ?? "";
  const benchmark = sp.get("benchmark");
  const ids = useMemo(
    () => [
      ...new Set(
        tasksParam
          .split(",")
          .map((s) => s.trim())
          .filter(Boolean),
      ),
    ],
    [tasksParam],
  );

  const setParam = useCallback(
    (key: string, value: string | null) => {
      setSp(
        (prev) => {
          const next = new URLSearchParams(prev);
          if (value) next.set(key, value);
          else next.delete(key);
          return next;
        },
        { replace: true },
      );
    },
    [setSp],
  );
  const setIds = (next: string[]) => setParam("tasks", next.join(",") || null);
  const ready = ids.length >= MIN_TASKS;

  return (
    <>
      <PageHeader
        title={t("compare:title")}
        extra={
          ready ? (
            <Button href={compareExportUrl(ids)} download icon={<DownloadOutlined aria-hidden />}>
              {t("compare:export")}
            </Button>
          ) : null
        }
      />
      <Space direction="vertical" size={16} style={{ width: "100%" }}>
        <Card size="small">
          <TaskMultiPicker ids={ids} onChange={setIds} />
        </Card>
        {ready ? (
          <CompareBody ids={ids} benchmark={benchmark} onBenchmark={(ref) => setParam("benchmark", ref)} />
        ) : (
          <Card size="small">
            <EmptyState title={t("compare:empty.title")} description={t("compare:empty.description")} />
          </Card>
        )}
      </Space>
    </>
  );
}
