import { DeleteOutlined, PlayCircleOutlined, PlusOutlined } from "@ant-design/icons";
import { Button, Card, Checkbox, Input, InputNumber, Segmented, Select, Space, Table, Typography } from "antd";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { testScorer } from "../../api/endpoints/custom";
import { useTasks } from "../../api/hooks/queries";
import type { ScorerTestRequest, ScorerTestResponse } from "../../api/types";
import { ErrorAlert } from "../../components/ErrorAlert";
import { benchmarkLabel } from "../../utils/spec";
import { emptyRow, parseRow, type TestRow } from "./scorerRows";
import { ScorerResults } from "./ScorerResults";

const MAX_ROWS = 50;
const MONO = "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace";

type Mode = "rows" | "task";

/** Right-hand card: editable sample rows or rows pulled from a finished task, then `POST /scorers/test`. */
export function ScorerTryout({
  code,
  rows,
  onRowsChange,
  onResult,
}: {
  code: string;
  rows: TestRow[];
  onRowsChange: (rows: TestRow[]) => void;
  /** Reports the latest response (null on a transport error) with the code it ran. */
  onResult: (res: ScorerTestResponse | null, code: string) => void;
}) {
  const { t } = useTranslation();
  const [mode, setMode] = useState<Mode>("rows");
  const [taskId, setTaskId] = useState<string | undefined>();
  const [benchmark, setBenchmark] = useState<string | undefined>();
  const [limit, setLimit] = useState(20);
  const [onlyWrong, setOnlyWrong] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [result, setResult] = useState<{ res: ScorerTestResponse; fromTask: boolean } | null>(null);
  const [showIssues, setShowIssues] = useState(false);

  const tasks = useTasks({ status: ["completed"], page_size: 100 }, { poll: false });
  const taskItems = tasks.data?.items ?? [];
  const task = taskItems.find((x) => x.task_id === taskId);

  const parsed = rows.map(parseRow);
  const issues = parsed.map((p) => (p.ok ? null : p.issue));
  const hasIssue = issues.some((x) => x !== null);
  const patch = (key: string, p: Partial<TestRow>) =>
    onRowsChange(rows.map((r) => (r.key === key ? { ...r, ...p } : r)));

  const run = async () => {
    let body: ScorerTestRequest;
    if (mode === "rows") {
      if (hasIssue) {
        setShowIssues(true);
        return;
      }
      body = {
        code,
        rows: parsed.flatMap((p) => (p.ok ? [p.value] : [])),
        from_task: null,
      };
    } else {
      if (!taskId || !benchmark) return;
      body = {
        code,
        rows: null,
        from_task: { task_id: taskId, benchmark, subset: null, limit, only_wrong: onlyWrong },
      };
    }
    setBusy(true);
    setError(null);
    try {
      const res = await testScorer(body);
      setResult({ res, fromTask: mode === "task" });
      onResult(res, code);
    } catch (e) {
      setError(e);
      setResult(null);
      onResult(null, code);
    } finally {
      setBusy(false);
    }
  };

  const cellLabel = (field: string, n: number) => t("scoring:scorer.test.cell", { field, n });

  return (
    <Card title={t("scoring:scorer.test.title")}>
      <Typography.Paragraph type="secondary">{t("scoring:scorer.test.help")}</Typography.Paragraph>
      <Segmented
        aria-label={t("scoring:scorer.test.modeLabel")}
        value={mode}
        onChange={(m) => setMode(m as Mode)}
        options={[
          { value: "rows", label: t("scoring:scorer.test.modeRows") },
          { value: "task", label: t("scoring:scorer.test.modeTask") },
        ]}
        style={{ marginBottom: 12 }}
      />
      {mode === "rows" ? (
        <>
          <Table<TestRow>
            size="small"
            rowKey="key"
            dataSource={rows}
            pagination={false}
            scroll={{ x: "max-content" }}
            locale={{ emptyText: t("scoring:scorer.test.noRows") }}
            columns={[
              { title: "#", width: 40, render: (_, __, i) => i + 1 },
              {
                title: "sample (JSON)",
                width: 220,
                render: (_, r, i) => {
                  const bad = issues[i] === "sampleJson";
                  return (
                    <>
                      <Input.TextArea
                        aria-label={cellLabel("sample", i + 1)}
                        value={r.sampleText}
                        autoSize={{ minRows: 1, maxRows: 6 }}
                        status={showIssues && bad ? "error" : undefined}
                        style={{ fontFamily: MONO, fontSize: 12 }}
                        onChange={(e) => patch(r.key, { sampleText: e.target.value })}
                      />
                      {bad ? (
                        <Typography.Text type="danger" style={{ fontSize: 12 }} role={showIssues ? "alert" : undefined}>
                          {t("scoring:scorer.test.badSample", { n: i + 1 })}
                        </Typography.Text>
                      ) : null}
                    </>
                  );
                },
              },
              ...(["prediction", "extracted", "reference"] as const).map((f) => ({
                title: f,
                width: f === "prediction" ? 200 : 150,
                render: (_: unknown, r: TestRow, i: number) => (
                  <>
                    <Input.TextArea
                      aria-label={cellLabel(f, i + 1)}
                      value={r[f]}
                      autoSize={{ minRows: 1, maxRows: 6 }}
                      onChange={(e) => patch(r.key, { [f]: e.target.value } as Partial<TestRow>)}
                    />
                    {f === "reference" && issues[i] === "referenceJson" ? (
                      <Typography.Text type="danger" style={{ fontSize: 12 }}>
                        {t("scoring:scorer.test.badReference", { n: i + 1 })}
                      </Typography.Text>
                    ) : null}
                  </>
                ),
              })),
              {
                title: "",
                width: 40,
                render: (_, r, i) => (
                  <Button
                    type="text"
                    danger
                    icon={<DeleteOutlined aria-hidden />}
                    aria-label={t("scoring:scorer.test.removeRow", { n: i + 1 })}
                    onClick={() => onRowsChange(rows.filter((x) => x.key !== r.key))}
                  />
                ),
              },
            ]}
          />
          <Button
            style={{ marginTop: 8 }}
            icon={<PlusOutlined aria-hidden />}
            disabled={rows.length >= MAX_ROWS}
            onClick={() => onRowsChange([...rows, emptyRow()])}
          >
            {t("scoring:scorer.test.addRow")}
          </Button>
        </>
      ) : (
        <Space direction="vertical" size={8} style={{ width: "100%" }}>
          <Typography.Text type="secondary">{t("scoring:scorer.test.taskHelp")}</Typography.Text>
          {tasks.isError ? <ErrorAlert error={tasks.error} onRetry={() => void tasks.refetch()} compact /> : null}
          <div>
            <label htmlFor="scorer-test-task" style={{ display: "block", marginBottom: 2 }}>
              {t("scoring:scorer.test.task")}
            </label>
            <Select
              id="scorer-test-task"
              style={{ width: "100%" }}
              showSearch
              optionFilterProp="label"
              loading={tasks.isLoading}
              value={taskId}
              placeholder={t("scoring:scorer.test.taskPlaceholder")}
              notFoundContent={t("scoring:scorer.test.noTasks")}
              options={taskItems.map((x) => ({ value: x.task_id, label: `${x.name} · ${x.model_label}` }))}
              onChange={(id: string) => {
                setTaskId(id);
                setBenchmark(taskItems.find((x) => x.task_id === id)?.benchmark_refs[0]);
              }}
            />
          </div>
          <div>
            <label htmlFor="scorer-test-benchmark" style={{ display: "block", marginBottom: 2 }}>
              {t("scoring:scorer.test.benchmark")}
            </label>
            <Select
              id="scorer-test-benchmark"
              style={{ width: "100%" }}
              disabled={!task}
              value={benchmark}
              placeholder={t("scoring:scorer.test.benchmarkPlaceholder")}
              options={(task?.benchmark_refs ?? []).map((ref) => ({ value: ref, label: benchmarkLabel(ref) }))}
              onChange={setBenchmark}
            />
          </div>
          <Space wrap>
            <label htmlFor="scorer-test-limit">{t("scoring:scorer.test.limit")}</label>
            <InputNumber
              id="scorer-test-limit"
              min={1}
              max={200}
              precision={0}
              value={limit}
              onChange={(v) => setLimit(typeof v === "number" ? v : 20)}
            />
            <Checkbox checked={onlyWrong} onChange={(e) => setOnlyWrong(e.target.checked)}>
              {t("scoring:scorer.test.onlyWrong")}
            </Checkbox>
          </Space>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {t("scoring:scorer.test.taskNote")}
          </Typography.Text>
        </Space>
      )}
      <div style={{ marginTop: 12 }}>
        <Button
          type="primary"
          icon={<PlayCircleOutlined aria-hidden />}
          loading={busy}
          disabled={mode === "task" && (!taskId || !benchmark)}
          onClick={() => void run()}
        >
          {t("common:action.run")}
        </Button>
      </div>
      {error ? <ErrorAlert error={error} compact /> : null}
      {result ? <ScorerResults res={result.res} fromTask={result.fromTask} /> : null}
    </Card>
  );
}
