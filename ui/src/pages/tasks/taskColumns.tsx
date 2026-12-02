import type { TFunction } from "i18next";
import { Link } from "react-router-dom";
import { formatTime } from "../../i18n/datetime";
import type { ResourceColumn } from "../../components/resourceTable/ResourceTable";
import { Badge } from "../../components/ui/badge";
import { localizedLabel, TASK_PHASES, type Task, type TaskKind } from "../../tasksApi";
import { TaskDuration, TaskGroupTag, TaskNode, TaskOutcomeCell, TaskState } from "./taskDisplay";
import TaskRowMenu from "./TaskRowMenu";

export const TASK_TABLE_ID = "tasks";

/** The table's columns. kinds are what the category offers; filters are what the address holds. */
export function taskColumns({ t, language, kinds, filters, now, onChanged, onGroup }: {
  t: TFunction<"tasks">;
  language: string;
  kinds: TaskKind[];
  filters: { kind: string[]; phase: string[] };
  now: number;
  onChanged: () => void;
  /** A row's run group was chosen: the list narrows to it. */
  onGroup: (group: string) => void;
}): ResourceColumn<Task>[] {
  return [
    {
      key: "title", title: t("columns.title"), width: 260, role: "name",
      render: (_: unknown, task) => (
        <div className="flex min-w-0 flex-col">
          <Link to={task.link} className="truncate" title={task.title}>{task.title}</Link>
          {task.parent && <span className="truncate text-label text-fg-muted" title={task.parent.name}>{task.parent.name}</span>}
          {task.group && <TaskGroupTag group={task.group} label={t("group.filterBy", { group: task.group })} onChoose={onGroup} />}
        </div>
      ),
    },
    {
      key: "kind", title: t("columns.kind"), width: 110,
      filters: kinds.map((kind) => ({ value: kind.kind, text: localizedLabel(kind.label, language) })),
      filteredValue: filters.kind.length ? filters.kind : null,
      render: (_: unknown, task) => <Badge color="gray">{localizedLabel(task.kind_label, language) || task.kind}</Badge>,
    },
    {
      key: "phase", title: t("columns.phase"), width: 150,
      filters: TASK_PHASES.map((phase) => ({ value: phase, text: t(`phase.${phase}`) })),
      filteredValue: filters.phase.length ? filters.phase : null,
      render: (_: unknown, task) => <TaskState task={task} />,
    },
    { key: "result", title: t("columns.result"), width: 160, render: (_: unknown, task) => <TaskOutcomeCell task={task} /> },
    { key: "node", title: t("columns.node"), width: 160, render: (_: unknown, task) => <TaskNode task={task} /> },
    { key: "created_by", title: t("columns.createdBy"), width: 110, render: (_: unknown, task) => task.created_by?.username || <span className="text-fg-muted">—</span> },
    {
      key: "created_at", title: t("columns.createdAt"), width: 160,
      render: (_: unknown, task) => (
        <div className="flex flex-col">
          <span>{formatTime(task.created_at)}</span>
          <TaskDuration task={task} now={now} />
        </div>
      ),
    },
    { key: "actions", title: t("columns.actions"), width: 64, role: "actions", render: (_: unknown, task) => <TaskRowMenu task={task} onChanged={onChanged} /> },
  ];
}
