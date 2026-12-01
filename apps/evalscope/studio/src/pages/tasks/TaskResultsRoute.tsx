import TaskDetailPage from "./TaskDetailPage";

/** `/tasks/:taskId/results` — shareable address of the results tab. */
export default function TaskResultsRoute() {
  return <TaskDetailPage initialTab="results" />;
}
