import { useEffect, useState } from "react";
import { appJobsApi, type AppJobRunGroup } from "../../appJobsApi";
import type { Task } from "../../tasksApi";
import JobGroupVerdict from "../apps/jobs/JobGroupVerdict";

/**
 * The one instance every listed job run belongs to, when the list holds job
 * runs and all of them name the same instance as their parent; "" otherwise
 * (a group name is per instance, so runs of several instances have no one
 * summary).
 */
export function soleRunInstance(tasks: Task[]): string {
  const runs = tasks.filter((task) => task.kind === "app_job_run");
  if (runs.length === 0) return "";
  const ids = new Set(runs.map((task) => (task.parent?.kind === "app_instance" ? task.parent.id : "")));
  const [id] = [...ids];
  return ids.size === 1 && id ? id : "";
}

/**
 * TaskGroupVerdict is the result of the run group the list is narrowed to,
 * as the server sums it up (the worst verdict of its ended runs and how many
 * reported each), when every listed job run is of one instance. The summary
 * is read once per instance and group; when it cannot be read nothing is
 * shown.
 */
export default function TaskGroupVerdict({ tasks, group }: { tasks: Task[]; group: string }) {
  const instanceID = group ? soleRunInstance(tasks) : "";
  const [summary, setSummary] = useState<{ key: string; group: AppJobRunGroup | null }>();
  const key = instanceID ? `${instanceID}\n${group}` : "";
  useEffect(() => {
    if (!key) return;
    let alive = true;
    appJobsApi.group(instanceID, group).then(
      (got) => { if (alive) setSummary({ key, group: got }); },
      () => { if (alive) setSummary({ key, group: null }); },
    );
    return () => { alive = false; };
  }, [key, instanceID, group]);
  if (!key || summary?.key !== key || !summary.group) return null;
  return <JobGroupVerdict summary={summary.group} />;
}
