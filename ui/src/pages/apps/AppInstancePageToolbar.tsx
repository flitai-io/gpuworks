import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import { Segmented } from "../../ui-kit/Segmented";
import type { AppInstance, AppJob, AppWebView } from "../../appsApi";
import { useAppText } from "./appDisplay";
import ActionMenu, { type MenuEntry } from "./AppViewMenu";
import type { useInstanceActions } from "./useInstanceActions";

// A view switch of this many views or fewer is a row of buttons; more is a select.
const SEGMENTED_MAX = 4;

/** The choice of the app's web interface (its views), when it has two or more. */
function ViewSwitch({ views, value, onChange, collapsed }: { views: AppWebView[]; value: string; onChange: (key: string) => void; collapsed: boolean }) {
  const { t } = useTranslation("apps");
  const text = useAppText();
  const options = views.map((view) => ({ value: view.key, label: text(view.label, view.key) }));
  if (views.length <= SEGMENTED_MAX && !collapsed) return <Segmented label={t("instancePage.view")} value={value} onChange={onChange} options={options} />;
  return <div className="w-44"><OptionSelect aria-label={t("instancePage.view")} value={value} onChange={onChange} options={options} /></div>;
}

/**
 * The instance page's toolbar: the choice between the app's interfaces, a
 * menu of its jobs to run, a new tab with the app, full screen, and a menu of
 * what the server lets an administrator do with the instance (start, stop,
 * restart, delete; delete last, in red). Below the narrow width everything
 * but the view choice folds into that one menu, so no action is offered
 * twice. Each action shows only when the server's `actions` allow it and the
 * page can do it now.
 */
export default function AppInstancePageToolbar({ instance, jobs, views, view, onView, collapsed, canOpenTab, onOpenTab, canFullscreen, onFullscreen, onRunJob, actions }: {
  instance: AppInstance;
  jobs: AppJob[];
  /** The views the user can choose between; [] when there is nothing to choose. */
  views: AppWebView[];
  view?: string;
  onView: (key: string) => void;
  /** The window is narrow: the actions fold into the menu. */
  collapsed: boolean;
  canOpenTab: boolean;
  onOpenTab: () => void;
  canFullscreen: boolean;
  onFullscreen: () => void;
  onRunJob: (job: string) => void;
  actions: ReturnType<typeof useInstanceActions>;
}) {
  const { t } = useTranslation("apps");
  const { t: tJobs } = useTranslation("appJobs");
  const text = useAppText();
  const can = (action: string) => instance.actions.includes(action);
  const runnable = can("run_jobs") ? jobs : [];

  const lifecycle: MenuEntry[] = [
    ...(can("start") ? [{ key: "start", label: t("actions.start"), onSelect: () => actions.start(instance) }] : []),
    ...(can("stop") ? [{ key: "stop", label: t("actions.stop"), onSelect: () => actions.stop(instance) }] : []),
    ...(can("restart") ? [{ key: "restart", label: t("actions.restart"), onSelect: () => actions.restart(instance) }] : []),
    ...(can("delete") ? [{ key: "delete", label: t("actions.delete"), danger: true, onSelect: () => actions.remove(instance) }] : []),
  ];
  const jobEntries: MenuEntry[] = runnable.map((job) => ({
    key: `job-${job.name}`, label: tJobs("jobs.runAria", { job: text(job.title, job.name) }), onSelect: () => onRunJob(job.name),
  }));
  const switcher = views.length > 0 && view !== undefined ? <ViewSwitch views={views} value={view} onChange={onView} collapsed={collapsed} /> : null;

  if (collapsed) {
    const folded: MenuEntry[] = [
      ...jobEntries,
      ...(canOpenTab ? [{ key: "tab", label: t("instancePage.newTab"), onSelect: onOpenTab }] : []),
      ...(canFullscreen ? [{ key: "fullscreen", label: t("instancePage.fullscreen"), onSelect: onFullscreen }] : []),
      ...lifecycle,
    ];
    return (
      <div role="toolbar" aria-label={t("instancePage.toolbar")} className="flex flex-wrap items-center gap-2">
        {switcher}
        <ActionMenu label={t("instancePage.more")} entries={folded} />
      </div>
    );
  }
  return (
    <div role="toolbar" aria-label={t("instancePage.toolbar")} className="flex flex-wrap items-center gap-2">
      {switcher}
      <ActionMenu label={tJobs("jobs.runMenu")} entries={jobEntries} align="start"
        trigger={<Button variant="primary" trailingIcon={ConsoleIcon.chevronDown}>{tJobs("jobs.runMenu")}</Button>} />
      {canOpenTab && <Button variant="secondary" onClick={onOpenTab}>{t("instancePage.newTab")}</Button>}
      {canFullscreen && <Button variant="secondary" onClick={onFullscreen}>{t("instancePage.fullscreen")}</Button>}
      <ActionMenu label={t("instancePage.more")} entries={lifecycle} />
    </div>
  );
}
