import { CloseOutlined } from "@ant-design/icons";
import { keepPreviousData, useQueries, useQuery } from "@tanstack/react-query";
import { App, AutoComplete, Button, Select, Space, Tag, Typography } from "antd";
import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { getTask, listTasks } from "../../api/endpoints/tasks";
import { qk } from "../../api/hooks/queries";
import { errorText } from "../../components/ErrorAlert";
import { formatTime } from "../../utils/format";

export const MIN_TASKS = 2;
export const MAX_TASKS = 8;

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value);
  useEffect(() => {
    const h = setTimeout(() => setV(value), ms);
    return () => clearTimeout(h);
  }, [value, ms]);
  return v;
}

/**
 * Picks the completed tasks to compare. The selection lives in the parent (URL
 * `tasks`); this component only asks the API for names and candidates.
 */
export function TaskMultiPicker({ ids, onChange }: { ids: string[]; onChange: (ids: string[]) => void }) {
  const { t } = useTranslation();
  const { message } = App.useApp();
  const [search, setSearch] = useState("");
  const [batch, setBatch] = useState("");
  const [batching, setBatching] = useState(false);
  const q = useDebounced(search.trim(), 250);
  const full = ids.length >= MAX_TASKS;

  const details = useQueries({
    queries: ids.map((id) => ({
      queryKey: qk.task(id),
      queryFn: () => getTask(id),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const labelOf = (i: number) => {
    const d = details[i]?.data;
    return d ? `${d.name} · ${d.model_label}` : ids[i];
  };

  const candidates = useQuery({
    queryKey: ["compare", "picker", q],
    queryFn: () => listTasks({ status: ["completed"], q, page_size: 20 }),
    placeholderData: keepPreviousData,
  });
  const options = useMemo(
    () =>
      (candidates.data?.items ?? [])
        .filter((tk) => !ids.includes(tk.task_id))
        .map((tk) => ({
          value: tk.task_id,
          label: `${tk.name} · ${tk.model_label} · ${formatTime(tk.created_at)}`,
          title: tk.task_id,
        })),
    [candidates.data, ids],
  );
  const batchOptions = useMemo(() => {
    const counts = new Map<string, number>();
    for (const tk of candidates.data?.items ?? []) counts.set(tk.batch_id, (counts.get(tk.batch_id) ?? 0) + 1);
    return [...counts.entries()].map(([value, n]) => ({
      value,
      label: `${value} · ${t("compare:picker.batchCount", { count: n })}`,
    }));
  }, [candidates.data, t]);

  async function addBatch() {
    const id = batch.trim();
    if (!id) return;
    setBatching(true);
    try {
      const res = await listTasks({ status: ["completed"], batch_id: id, page_size: 50 });
      const fresh = res.items.map((tk) => tk.task_id).filter((x) => !ids.includes(x));
      if (!fresh.length) {
        message.info(
          res.items.length
            ? t("compare:picker.batchAllAdded", { batch: id })
            : t("compare:picker.batchEmpty", { batch: id }),
        );
        return;
      }
      const room = Math.max(0, MAX_TASKS - ids.length);
      if (fresh.length > room) message.warning(t("compare:picker.batchTruncated", { max: MAX_TASKS, count: room }));
      onChange([...ids, ...fresh.slice(0, room)]);
      setBatch("");
    } catch (e) {
      message.error(errorText(e));
    } finally {
      setBatching(false);
    }
  }

  return (
    <Space direction="vertical" size={12} style={{ width: "100%" }}>
      <Space wrap size={[8, 8]} align="center">
        <Typography.Text strong>{t("compare:picker.label")}</Typography.Text>
        {ids.map((id, i) => (
          <Tag key={id} style={{ margin: 0, paddingInlineEnd: 2 }}>
            {labelOf(i)}
            <Button
              type="text"
              size="small"
              aria-label={t("compare:picker.remove", { name: labelOf(i) })}
              icon={<CloseOutlined aria-hidden />}
              style={{ height: 20, width: 20, minWidth: 20 }}
              onClick={() => onChange(ids.filter((x) => x !== id))}
            />
          </Tag>
        ))}
        <Select
          key={ids.length}
          showSearch
          filterOption={false}
          value={undefined}
          disabled={full}
          loading={candidates.isFetching}
          aria-label={t("compare:picker.add")}
          placeholder={t("compare:picker.addPlaceholder")}
          style={{ minWidth: 260 }}
          popupMatchSelectWidth={false}
          onSearch={setSearch}
          options={options}
          notFoundContent={t("compare:picker.noCandidates")}
          onSelect={(id) => {
            if (!id) return;
            setSearch("");
            onChange([...ids, id]);
          }}
        />
      </Space>
      <Space wrap size={[8, 8]}>
        <AutoComplete
          aria-label={t("compare:picker.batchLabel")}
          placeholder={t("compare:picker.batchPlaceholder")}
          value={batch}
          options={batchOptions}
          onChange={setBatch}
          filterOption={(input, opt) => (opt?.value ?? "").toLowerCase().includes(input.toLowerCase())}
          style={{ width: 300 }}
          disabled={full}
        />
        <Button onClick={() => void addBatch()} loading={batching} disabled={full || !batch.trim()}>
          {t("compare:picker.selectBatch")}
        </Button>
        <Typography.Text type={ids.length > MAX_TASKS ? "danger" : "secondary"}>
          {full
            ? t("compare:picker.limit", { max: MAX_TASKS })
            : t("compare:picker.count", { count: ids.length, min: MIN_TASKS, max: MAX_TASKS })}
        </Typography.Text>
      </Space>
    </Space>
  );
}
