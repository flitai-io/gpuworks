import { Button, Input, Space, Switch, Typography } from "antd";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { getTaskLog } from "../../api/endpoints/tasks";
import { ErrorAlert } from "../../components/ErrorAlert";
import { PageSkeleton } from "../../components/misc";

const PAGE = 500;
export const LOG_POLL_MS = 2000;

/**
 * Task log: tail page first, "follow" polls increments from tail_line,
 * "load earlier" prepends the previous page. Search highlights matches.
 */
export function LogViewer({ taskId, live }: { taskId: string; live: boolean }) {
  const { t } = useTranslation();
  const [lines, setLines] = useState<string[] | null>(null);
  const [head, setHead] = useState(0);
  const [tail, setTail] = useState(0);
  const [total, setTotal] = useState(0);
  const [error, setError] = useState<unknown>(null);
  const [follow, setFollow] = useState(live);
  const [q, setQ] = useState("");
  const box = useRef<HTMLDivElement>(null);
  const tailRef = useRef(0);

  const split = (text: string) => (text ? text.split("\n") : []);

  const loadTail = useCallback(async () => {
    setError(null);
    try {
      const r = await getTaskLog(taskId, { page: PAGE });
      setLines(split(r.text));
      setHead(r.head_line);
      setTail(r.tail_line);
      tailRef.current = r.tail_line;
      setTotal(r.total_lines);
    } catch (e) {
      setError(e);
    }
  }, [taskId]);

  useEffect(() => {
    void loadTail();
  }, [loadTail]);

  useEffect(() => {
    if (!follow || !live) return;
    const id = setInterval(async () => {
      try {
        const r = await getTaskLog(taskId, { start_line: tailRef.current, page: PAGE });
        if (r.tail_line > tailRef.current) {
          const more = split(r.text);
          setLines((prev) => [...(prev ?? []), ...more]);
          tailRef.current = r.tail_line;
          setTail(r.tail_line);
        }
        setTotal(r.total_lines);
      } catch {
        /* transient; the next tick retries */
      }
    }, LOG_POLL_MS);
    return () => clearInterval(id);
  }, [follow, live, taskId]);

  useEffect(() => {
    if (follow && box.current) box.current.scrollTop = box.current.scrollHeight;
  }, [lines, follow]);

  const loadEarlier = async () => {
    const start = Math.max(0, head - PAGE);
    try {
      const r = await getTaskLog(taskId, { start_line: start, page: head - start });
      setLines((prev) => [...split(r.text), ...(prev ?? [])]);
      setHead(start);
    } catch (e) {
      setError(e);
    }
  };

  const matches = useMemo(() => {
    if (!q || !lines) return 0;
    const ql = q.toLowerCase();
    return lines.filter((l) => l.toLowerCase().includes(ql)).length;
  }, [q, lines]);

  if (error && !lines) return <ErrorAlert error={error} onRetry={() => void loadTail()} />;
  if (!lines) return <PageSkeleton rows={6} />;

  const render = (line: string, i: number) => {
    if (!q) return <div key={i}>{line || " "}</div>;
    const idx = line.toLowerCase().indexOf(q.toLowerCase());
    if (idx < 0) return <div key={i}>{line || " "}</div>;
    return (
      <div key={i}>
        {line.slice(0, idx)}
        <mark>{line.slice(idx, idx + q.length)}</mark>
        {line.slice(idx + q.length)}
      </div>
    );
  };

  return (
    <Space direction="vertical" style={{ width: "100%" }}>
      <Space wrap style={{ justifyContent: "space-between", width: "100%" }}>
        <Space wrap>
          <Input.Search
            allowClear
            aria-label={t("tasks:log.search")}
            placeholder={t("tasks:log.search")}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            style={{ width: 240 }}
          />
          {q ? <Typography.Text type="secondary">{t("tasks:log.matches", { count: matches })}</Typography.Text> : null}
        </Space>
        <Space wrap>
          {live ? (
            <Space>
              <Switch size="small" checked={follow} onChange={setFollow} aria-label={t("tasks:log.follow")} />
              <span>{t("tasks:log.follow")}</span>
            </Space>
          ) : null}
          <Button size="small" onClick={() => void loadTail()}>
            {t("common:action.refresh")}
          </Button>
        </Space>
      </Space>
      {head > 0 ? (
        <Button size="small" onClick={() => void loadEarlier()}>
          {t("tasks:log.earlier", { count: Math.min(PAGE, head) })}
        </Button>
      ) : null}
      {lines.length === 0 ? (
        <Typography.Text type="secondary">{t("tasks:log.empty")}</Typography.Text>
      ) : (
        <div className="studio-log" ref={box} role="log" aria-label={t("tasks:log.label")} tabIndex={0}>
          {lines.map(render)}
        </div>
      )}
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        {t("tasks:log.range", { from: head + 1, to: tail, total })}
      </Typography.Text>
    </Space>
  );
}
