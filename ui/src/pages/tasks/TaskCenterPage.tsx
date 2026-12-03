import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useSearchParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { Input } from "../../components/ui/input";
import { TabItem, Tabs, TabsList } from "../../components/ui/tabs";
import { useIsAdmin } from "../../components/useIsAdmin";
import PageHeader from "../../components/PageHeader";
import ResourceTable from "../../components/resourceTable/ResourceTable";
import NodePicker from "../../nodes/NodePicker";
import { listParamValues } from "../../listParams";
import { apiErrorText } from "../../apiError";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";
import { localizedLabel, type TaskCategory, type TaskKind } from "../../tasksApi";
import { TASK_TABLE_ID, taskColumns } from "./taskColumns";
import TaskGroupVerdict from "./TaskGroupVerdict";
import { useTaskList, type Schedule } from "./useTaskList";

/**
 * TaskCenterPage lists the work the platform runs for a person, across kinds:
 * what they submitted, and for an administrator the platform's own operations.
 * Its filters live in the address under the list API's own parameter names, so
 * a link opens it already narrowed (/tasks?kind=app_job_run&phase=running), and a job run's
 * group tag, or a group name typed into the group box, narrows it to that run
 * group (?group=; the server refuses a name that cannot be one). Narrowed to
 * a group whose listed runs are all of one instance, the group's verdict is
 * shown beside the box. A
 * running list refreshes itself, ever more slowly, and stops once every task
 * shown has ended. pollBaseMs, pollMaxMs and schedule are the cadence; only
 * tests change them.
 */
export default function TaskCenterPage({ pollBaseMs, pollMaxMs, schedule, now = Date.now }: { pollBaseMs?: number; pollMaxMs?: number; schedule?: Schedule; now?: () => number }) {
  const { t, i18n } = useTranslation("tasks");
  const isAdmin = useIsAdmin();
  const [params, setParams] = useSearchParams();

  // The address is the state: written back with replace so filters do not fill the history.
  const category: TaskCategory = params.get("category") === "system" && isAdmin ? "system" : "submitted";
  const filters = { kind: listParamValues(params, "kind"), phase: listParamValues(params, "phase") };
  const node = params.get("node") ?? "";
  const q = params.get("q") ?? "";
  const group = (params.get("group") ?? "").trim();
  const write = (patch: Record<string, string | string[] | undefined>) => {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(patch)) {
      const text = Array.isArray(value) ? value.join(",") : value ?? "";
      if (text) next.set(key, text); else next.delete(key);
    }
    if (next.toString() !== params.toString()) setParams(next, { replace: true });
  };

  const list = useTaskList({ category, kind: filters.kind, phase: filters.phase, node: node || undefined, q, group: group || undefined }, { baseMs: pollBaseMs, maxMs: pollMaxMs, schedule });

  // The kind filter keeps its options while the next answer is on its way.
  const knownKinds = useRef<{ category: TaskCategory; kinds: TaskKind[] }>({ category, kinds: [] });
  if (list.kinds.length) knownKinds.current = { category, kinds: list.kinds };
  const kinds = knownKinds.current.category === category ? knownKinds.current.kinds : [];

  const [draft, setDraft] = useState(q);
  useEffect(() => { setDraft(q); }, [q]);
  const commitSearch = (value: string) => { list.touch(); write({ q: value.trim() }); };
  const [groupDraft, setGroupDraft] = useState(group);
  useEffect(() => { setGroupDraft(group); }, [group]);
  const commitGroup = (value: string) => { list.touch(); write({ group: value.trim() }); };

  const filtering = filters.kind.length > 0 || filters.phase.length > 0 || node !== "" || q !== "" || group !== "";
  const kindName = (kind: string) => localizedLabel(kinds.find((item) => item.kind === kind)?.label, i18n.language) || kind;

  // The search text and the node narrow the list outside the columns: listed as chips beside the column filters, each clearable.
  const nodeName = list.items.find((task) => task.node_uuid === node)?.node_name || node;
  const extraFilters = [
    ...(q ? [{ key: "q", name: t("filter.search"), value: q, onClear: () => { list.touch(); write({ q: undefined }); } }] : []),
    ...(group ? [{ key: "group", name: t("filter.group"), value: group, onClear: () => { list.touch(); write({ group: undefined }); } }] : []),
    ...(node ? [{ key: "node", name: t("filter.node"), value: nodeName, onClear: () => { list.touch(); write({ node: undefined }); } }] : []),
  ];

  const columns = taskColumns({ t, language: i18n.language, kinds, filters, now: now(), onChanged: list.reload, onGroup: (next) => { list.touch(); write({ group: next }); } });

  return (
    <>
      <PageHeader
        title={<span className="inline-flex items-center gap-1.5">{t("page.title")}<HelpTip content={t("page.umbrellaHelp")} label={t("page.umbrellaLabel")} /></span>}
        breadcrumbTitle={t("page.title")}
        description={t("page.description")}
        toolbar={isAdmin ? (
          <Tabs value={category} onValueChange={(next) => { list.touch(); write({ category: next === "system" ? "system" : undefined, kind: undefined, group: undefined }); }} variant="underline">
            <TabsList aria-label={t("tabs.label")}>
              <TabItem value="submitted" label={t("tabs.submitted")} />
              <TabItem value="system" label={t("tabs.system")} />
            </TabsList>
          </Tabs>
        ) : undefined}
      />
      {list.unavailable.length > 0 && (
        <Notice tone="warning" title={t("unavailable.title", { kinds: list.unavailable.map(kindName).join(t("unavailable.separator")) })}
          action={<Button variant="secondary" onClick={list.reload}>{t("list.retry")}</Button>} />
      )}
      <ResourceTable
        tableId={TASK_TABLE_ID}
        rowKey={(task) => `${task.kind}/${task.id}`}
        columns={columns}
        data={list.items}
        loading={list.loading || list.loadingMore}
        loadingRows={6}
        error={list.error}
        errorContent={list.error && (
          <Notice tone="danger" role="alert" title={t("list.loadFailed")} action={<Button variant="secondary" onClick={list.reload}>{t("list.retry")}</Button>}>{apiErrorText((key, options) => i18n.t(key, { ns: "common", ...options }), list.error)}</Notice>
        )}
        pagination={false}
        extraFilters={extraFilters}
        onRefresh={list.reload}
        updatedAt={list.updatedAt}
        onFiltersChange={(next) => { list.touch(); write({ kind: next.kind ?? [], phase: next.phase ?? [] }); }}
        toolbar={<div className="flex flex-wrap items-center gap-2">
          <Input type="search" size="sm" className="w-56" value={draft} placeholder={t("filter.search")} aria-label={t("filter.search")}
            onChange={(event) => { setDraft(event.target.value); if (!event.target.value && q) commitSearch(""); }}
            onKeyDown={(event) => { if (event.key === "Enter") commitSearch(draft); }} />
          <Input type="search" size="sm" className="w-44" value={groupDraft} placeholder={t("filter.group")} aria-label={t("filter.group")}
            onChange={(event) => { setGroupDraft(event.target.value); if (!event.target.value && group) commitGroup(""); }}
            onKeyDown={(event) => { if (event.key === "Enter") commitGroup(groupDraft); }} />
          <NodePicker allowClear size="small" style={{ width: 200 }} placeholder={t("filter.node")} aria-label={t("filter.node")} value={node || undefined}
            onChange={(next) => { list.touch(); write({ node: typeof next === "string" ? next : undefined }); }} />
          {group && <TaskGroupVerdict tasks={list.items} group={group} />}
        </div>}
        toolbarExtra={list.loading || list.loadingMore ? <Spinner label={t("list.loading")} /> : list.staleError ? (
          <span className="inline-flex items-center gap-2" role="status"><span className="text-fg-warning">{t("list.updateFailed")}</span><Button variant="ghost" size="sm" onClick={list.reload}>{t("list.retry")}</Button></span>
        ) : undefined}
        emptyDescription={t(filtering ? "empty.filtered" : category === "system" ? "empty.system" : "empty.submitted")}
        filteredEmptyDescription={t("empty.filtered")}
      />
      {list.next && !list.error && (
        <div className="flex justify-center pt-3">
          <Button variant="secondary" loading={list.loadingMore} onClick={list.loadMore}>{t("list.loadMore")}</Button>
        </div>
      )}
    </>
  );
}
