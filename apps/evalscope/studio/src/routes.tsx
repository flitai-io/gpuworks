import type { RouteObject } from "react-router-dom";
import { AppLayout } from "./components/AppLayout";
import { loadPage } from "./utils/staleBuild";

const page = (loader: () => Promise<{ default: React.ComponentType }>) => async () => ({
  Component: (await loadPage(loader)).default,
});

export const ROUTER_FUTURE = {
  v7_relativeSplatPath: true,
  v7_fetcherPersist: true,
  v7_normalizeFormMethod: true,
  v7_skipActionErrorRevalidation: true,
} as const;

export const routes: RouteObject[] = [
  {
    path: "/",
    element: <AppLayout />,
    children: [
      { index: true, lazy: page(() => import("./pages/overview/OverviewPage")) },
      { path: "new", lazy: page(() => import("./pages/wizard/NewEvalWizard")) },
      { path: "tasks", lazy: page(() => import("./pages/tasks/TaskListPage")) },
      { path: "tasks/:taskId", lazy: page(() => import("./pages/tasks/TaskDetailPage")) },
      { path: "tasks/:taskId/results", lazy: page(() => import("./pages/tasks/TaskResultsRoute")) },
      { path: "compare", lazy: page(() => import("./pages/compare/ComparePage")) },
      { path: "datasets", lazy: page(() => import("./pages/datasets/DatasetsPage")) },
      { path: "datasets/benchmarks/new", lazy: page(() => import("./pages/benchmark/BenchmarkEditor")) },
      { path: "datasets/benchmarks/:name", lazy: page(() => import("./pages/benchmark/BenchmarkEditor")) },
      { path: "scoring", lazy: page(() => import("./pages/scoring/ScoringPage")) },
      { path: "scoring/extractors/:id", lazy: page(() => import("./pages/scoring/ExtractorEditor")) },
      { path: "scoring/judges/:id", lazy: page(() => import("./pages/scoring/JudgeEditor")) },
      { path: "scoring/scorers/:name", lazy: page(() => import("./pages/scoring/ScorerEditor")) },
      { path: "endpoints", lazy: page(() => import("./pages/endpoints/EndpointsPage")) },
      { path: "templates", lazy: page(() => import("./pages/templates/TemplatesPage")) },
      { path: "templates/:id", lazy: page(() => import("./pages/templates/TaskSpecEditor")) },
      { path: "*", lazy: page(() => import("./pages/NotFoundPage")) },
    ],
  },
];
