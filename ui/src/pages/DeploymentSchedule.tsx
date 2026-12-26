import { TableAction } from "@/components/resourceTable/TableAction";
import { useIcon } from "../lib/icon-context";
import ResourceTable from "../components/resourceTable/ResourceTable";
import { Input } from "../components/ui/input";
import { Switch } from "../ui-kit/Switch";
import { OptionSelect } from "../ui-kit/OptionSelect";
import { useCallback, useEffect, useState } from "react";
import { message } from "../ui-kit/feedback";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { ConfirmPopover } from "../ui-kit/ConfirmPopover";
import { Button } from "../components/ui/button";
import { NumberInput } from "../ui-kit/NumberInput";
import { Alert } from "../pages/DeploymentControls";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { Deployment } from "../api";
import { deploymentScheduleApi, type LifecycleSchedule, type LifecycleScheduleRequest, type ScheduleAction } from "../deploymentScheduleApi";
import { APIError, apiErrorText } from "../apiError";
import { formatTime } from "../i18n/datetime";

// Monday first, as a week reads; the server counts 0 as Sunday.
const WEEK_ORDER = [1, 2, 3, 4, 5, 6, 0];
const TIME_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/;

// scheduleActions are the orders this deployment's schedule may give, as the
// server's schedule_capabilities allow them; a replica count is offered when
// the server allows it for the deployment (or, for PD, for one of its roles).
export function scheduleActions(dep: Deployment): ScheduleAction[] {
  const capabilities = dep.schedule_capabilities;
  const actions: ScheduleAction[] = [];
  if (capabilities?.sleep.ok) actions.push("sleep");
  if (capabilities?.wake.ok) actions.push("wake");
  if ((capabilities?.replicas ?? []).some((item) => item.ok)) actions.push("replicas");
  return actions;
}

// ScheduleRole is a replica count a schedule may set, with the server's bounds:
// role "" for any deployment but PD, one per role of a PD one. desired is what
// it runs now, where the count starts.
export interface ScheduleRole {
  role: string;
  minimum: number;
  maximum: number;
  desired: number;
}

// scheduleRoles are the replica counts the server lets the schedule set, in
// its order.
export function scheduleRoles(dep: Deployment): ScheduleRole[] {
  return (dep.schedule_capabilities?.replicas ?? []).filter((item) => item.ok).map((item) => {
    const role = item.role ?? "";
    const desired = role ? (dep.pd?.roles.find((entry) => entry.role === role)?.desired ?? item.minimum) : dep.replicas;
    return { role, minimum: item.minimum, maximum: item.maximum, desired };
  });
}

// scheduleRefusals are the server's reasons for the orders it does not offer,
// each once.
export function scheduleRefusals(dep: Deployment): string[] {
  const capabilities = dep.schedule_capabilities;
  if (!capabilities) return [];
  const reasons = [capabilities.sleep, capabilities.wake, ...capabilities.replicas].filter((item) => !item.ok && item.reason).map((item) => item.reason!);
  return [...new Set(reasons)];
}

// useSchedules loads a deployment's standing orders. The scheduling policy
// card reads the same rows for its summary that the editor lists, so the
// editor reloads them here after every change.
export function useSchedules(depID: number) {
  const { t: tCommon } = useTranslation("common");
  const [rows, setRows] = useState<LifecycleSchedule[] | null>(null);
  const [error, setError] = useState("");
  const load = useCallback(async () => {
    try {
      const result = await deploymentScheduleApi.list(depID);
      setRows(result.items);
      setError("");
    } catch (e) {
      setError(apiErrorText(tCommon, e));
    }
  }, [depID, tCommon]);
  useEffect(() => {
    setRows(null);
    void load();
  }, [load]);
  return { rows, error, load };
}

export type Schedules = ReturnType<typeof useSchedules>;

// scheduleRoleName is a PD role in words ("Prefill"); a role this build does
// not know shows as the server named it.
export function scheduleRoleName(t: TFunction<"deployments">, role: string): string {
  return t(`detail.pd.role.${role}`, { defaultValue: role });
}

// scheduleOrderText words what an order does: "Sleep (L2)", "Wake", "Set
// replicas to 3", "Set Decode replicas to 3" for a PD role.
export function scheduleOrderText(t: TFunction<"deployments">, row: Pick<LifecycleSchedule, "action" | "sleep_level" | "replicas" | "role">): string {
  if (row.action === "sleep") return t("automation.schedule.actionText.sleep", { level: row.sleep_level ?? "" });
  if (row.action === "wake") return t("automation.schedule.actionText.wake");
  return row.role
    ? t("automation.schedule.actionText.roleReplicas", { role: scheduleRoleName(t, row.role), count: row.replicas ?? "" })
    : t("automation.schedule.actionText.replicas", { count: row.replicas ?? "" });
}

// ScheduleSection is a deployment's standing orders: sleep, wake or a replica
// count at a time on some weekdays. Each occurrence runs once, a manual order
// given in between is not overridden, and a new or edited order fires from
// its next occurrence.
export default function ScheduleSection({ dep, schedules }: { dep: Deployment; schedules: Schedules }) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const { rows, error, load } = schedules;
  const [editing, setEditing] = useState<LifecycleSchedule | "new" | null>(null);
  const Loader = useIcon("loader");
  const [toggling, setToggling] = useState<number | null>(null);
  const [deleting, setDeleting] = useState<number | null>(null);
  const actions = scheduleActions(dep);

  const toBody = (row: LifecycleSchedule, enabled: boolean): LifecycleScheduleRequest => ({
    action: row.action, weekdays: row.weekdays, time: row.time, timezone: row.timezone,
    ...(row.action === "sleep" ? { sleep_level: row.sleep_level } : {}),
    ...(row.action === "replicas" ? { replicas: row.replicas, ...(row.role ? { role: row.role } : {}) } : {}),
    enabled,
  });
  const toggle = async (row: LifecycleSchedule, enabled: boolean) => {
    setToggling(row.id);
    try {
      await deploymentScheduleApi.update(dep.id, row.id, toBody(row, enabled));
      await load();
    } catch (e) {
      message.error(<span className="block whitespace-normal [overflow-wrap:anywhere]">{t("automation.schedule.saveFailed", { detail: apiErrorText(tCommon, e) })}</span>);
    } finally {
      setToggling(null);
    }
  };
  const remove = async (row: LifecycleSchedule) => {
    setDeleting(row.id);
    try {
      await deploymentScheduleApi.delete(dep.id, row.id);
      message.success(t("automation.schedule.deleted"));
      await load();
    } catch (e) {
      message.error(<span className="block whitespace-normal [overflow-wrap:anywhere]">{t("automation.schedule.deleteFailed", { detail: apiErrorText(tCommon, e) })}</span>);
    } finally {
      setDeleting(null);
    }
  };

  // Include cell padding and the longest named zone in this schedule.
  const timeWidth = Math.max(184, ...(rows ?? []).map(row => 72 + (row.timezone?.length ?? 0) * 10));
  const actionText = (row: Pick<LifecycleSchedule, "action" | "sleep_level" | "replicas" | "role">) => scheduleOrderText(t, row);

  return (
    <section aria-label={t("automation.schedule.title")}>
      <div className="inline-flex items-start gap-2" style={{ width: "100%", justifyContent: "space-between" }}>
        <p className="text-fg-muted" style={{ margin: 0, fontSize: 12 }}>{t("automation.schedule.hint")}</p>
        <Button size="sm" variant="tertiary" disabled={actions.length === 0} onClick={() => setEditing("new")}>{t("automation.schedule.add")}</Button>
      </div>
      {actions.length === 0 && (
        <p className="text-fg-muted" style={{ fontSize: 12, marginTop: 4 }}>
          {t("automation.schedule.noActions")}
          {scheduleRefusals(dep).map((reason) => (
            <span key={reason} style={{ display: "block" }}>{tCommon(`apiError.${reason}`, { engine: dep.engine, defaultValue: reason })}</span>
          ))}
        </p>
      )}
      <div className="mt-2">
        <ResourceTable<LifecycleSchedule> embedded tableId="deployment-schedules"
          rowKey="id"
          loading={rows === null && !error}
          data={rows ?? []}
          pagination={false}
          emptyDescription={t("automation.schedule.empty")}
          error={error ? new Error(error) : null}
          errorContent={error && (
            <Alert
              type="error"
              showIcon
              message={t("automation.schedule.loadFailed", { detail: error })}
              action={<Button size="sm" variant="tertiary" onClick={() => void load()}>{t("automation.retry")}</Button>}
            />
          )}
          columns={[
            { title: t("automation.schedule.columns.order"), key: "order", width: 110, className: "whitespace-normal overflow-visible text-clip [overflow-wrap:anywhere]", render: (_: unknown, row) => actionText(row) },
            { title: t("automation.schedule.columns.days"), key: "days", width: 220, minWidth: 220, className: "whitespace-nowrap", render: (_: unknown, row) => weekdaysText(t, row.weekdays) },
            {
              title: t("automation.schedule.columns.time"),
              key: "time", width: timeWidth, minWidth: timeWidth, className: "whitespace-nowrap",
              render: (_: unknown, row) => `${row.time} ${row.timezone || t("automation.schedule.serverZone")}`,
            },
            { title: t("automation.schedule.columns.next"), key: "next", width: 160, minWidth: 160, className: "whitespace-nowrap", render: (_: unknown, row) => (row.enabled && row.next_at ? formatTime(row.next_at) : "—") },
            {
              title: t("automation.schedule.columns.enabled"),
              key: "enabled", width: 80,
              render: (_: unknown, row) => (
                <div className="inline-flex items-center gap-1">
                  <Switch
                    labelVisibility="sr-only"
                    checked={row.enabled}
                    disabled={toggling === row.id || deleting === row.id}
                    aria-busy={toggling === row.id}
                    label={t("automation.schedule.enabledOf", { order: actionText(row), time: row.time })}
                    onCheckedChange={(on) => void toggle(row, on)}
                  />
                  {toggling === row.id && <span role="status"><Loader size={14} className="animate-spin" /></span>}
                </div>
              ),
            },
            {
              key: "actions", width: 100, role: "actions",
              render: (_: unknown, row) => (
                <div className="inline-flex items-center gap-1">
                  <TableAction icon="edit" label={t("automation.schedule.edit")} onClick={() => setEditing(row)} />
                  <ConfirmPopover
                    title={t("automation.schedule.deleteConfirm")}
                    confirmText={t("automation.schedule.delete")}
                    cancelText={t("detail.cancel")}
                    destructive
                    onConfirm={() => remove(row)}
                    trigger={<TableAction icon="delete" label={t("automation.schedule.delete")} hint={toggling === row.id ? t("rowBusy", { ns: "settings" }) : undefined} disabled={toggling === row.id} loading={deleting === row.id} />}
                  />
                </div>
              ),
            },
          ]}
        />
      </div>
      {editing && (
        <ScheduleModal
          dep={dep}
          row={editing === "new" ? null : editing}
          actions={actions}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            void load();
          }}
        />
      )}
    </section>
  );
}

function weekdaysText(t: TFunction<"deployments">, days: number[]): string {
  const named = new Set(days);
  if (named.size === 7) return t("automation.schedule.everyDay");
  return WEEK_ORDER.filter((day) => named.has(day)).map((day) => t(`automation.schedule.weekday.${day}`)).join(" ");
}

// ScheduleModal creates or edits one order. The checks it can make itself
// (a day, a time, a count) are made before anything is sent; whatever the
// server still refuses shows above the buttons.
function ScheduleModal({ dep, row, actions, onClose, onSaved }: {
  dep: Deployment;
  row: LifecycleSchedule | null;
  actions: ScheduleAction[];
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const offered = row && !actions.includes(row.action) ? [row.action, ...actions] : actions;
  const [action, setAction] = useState<ScheduleAction>(row?.action ?? offered[0] ?? "wake");
  const [weekdays, setWeekdays] = useState<number[]>(row?.weekdays ?? [1, 2, 3, 4, 5]);
  const [time, setTime] = useState(row?.time ?? "");
  const [timezone, setTimezone] = useState(row?.timezone ?? "");
  const [level, setLevel] = useState<1 | 2>(row?.sleep_level ?? 2);
  const roles = scheduleRoles(dep);
  // A PD deployment's count names its role; any other's names none.
  const pdRoles = roles.filter((item) => item.role !== "");
  const [role, setRole] = useState(row?.role || roles[0]?.role || "");
  const [replicas, setReplicas] = useState<number | null>(row?.replicas ?? (roles.find((item) => item.role === role)?.desired ?? dep.replicas));
  const [enabled, setEnabled] = useState(row?.enabled ?? true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  // The bounds are the server's, per role for PD; with none (an order the
  // server no longer offers) the server judges the count on save.
  const bound = roles.find((item) => item.role === role);

  const invalid = (() => {
    if (weekdays.length === 0) return t("automation.schedule.errors.weekdays");
    if (!TIME_PATTERN.test(time.trim())) return t("automation.schedule.errors.time");
    if (action === "replicas" && bound && (replicas == null || replicas < bound.minimum || replicas > bound.maximum)) {
      return t("automation.schedule.errors.replicas", { minimum: bound.minimum, maximum: bound.maximum });
    }
    return "";
  })();
  const [showInvalid, setShowInvalid] = useState(false);

  const save = async () => {
    if (saving) return;
    if (invalid) {
      setShowInvalid(true);
      return;
    }
    const body: LifecycleScheduleRequest = {
      action,
      weekdays: [...weekdays].sort((a, b) => a - b),
      time: time.trim(),
      timezone: timezone.trim(),
      ...(action === "sleep" ? { sleep_level: level } : {}),
      ...(action === "replicas" && replicas != null ? { replicas, ...(role ? { role } : {}) } : {}),
      enabled,
    };
    setSaving(true);
    setError("");
    try {
      if (row) await deploymentScheduleApi.update(dep.id, row.id, body);
      else await deploymentScheduleApi.create(dep.id, body);
      message.success(t("automation.schedule.saved"));
      onSaved();
    } catch (e) {
      setError(scheduleErrorText(e));
    } finally {
      setSaving(false);
    }
  };

  // SCHEDULE_INVALID names the field the server refused; word it by the
  // form's own label for that field.
  const scheduleErrorText = (e: unknown): string => {
    if (e instanceof APIError && e.code === "SCHEDULE_INVALID") {
      const field = String(e.params?.field ?? "");
      return tCommon("apiError.SCHEDULE_INVALID", {
        ...e.params,
        field: t(`automation.schedule.field.${field}`, { defaultValue: field }),
        defaultValue: e.fallback,
      });
    }
    return apiErrorText(tCommon, e);
  };

  return (
    <Dialog open disablePointerDismissal={saving} onOpenChange={(open, event) => {
      if (!open && saving) event.cancel();
      else if (!open) onClose();
    }}>
      <DialogContent nestedBackdrop className="flex flex-col"
        onKeyDownCapture={event => {
          // Select moves focus among options without committing until activation.
          if (event.key === "Tab" && event.target instanceof HTMLElement && event.target.getAttribute("role") === "option") {
            event.target.click();
          }
        }} closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving}>
        <DialogHeader><DialogTitle>{row ? t("automation.schedule.editTitle") : t("automation.schedule.addTitle")}</DialogTitle></DialogHeader>
        <div className="flex min-h-0 flex-col gap-3 overflow-y-auto" style={{ width: "100%" }}>
          <Field label={t("automation.schedule.field.action")}>
            <OptionSelect
              style={{ width: "100%" }}
              aria-label={t("automation.schedule.field.action")}
              value={action}
              onChange={value => setAction(value as ScheduleAction)}
              options={offered.map((value) => ({ value, label: t(`automation.schedule.actionName.${value}`) }))}
            />
          </Field>
          <Field label={t("automation.schedule.field.weekdays")}>
            <div className="inline-flex items-center gap-1 flex-wrap" role="group" aria-label={t("automation.schedule.field.weekdays")}>
              {WEEK_ORDER.map((day) => {
                const on = weekdays.includes(day);
                return (
                  <Button
                    key={day}
                    size="sm"
                    variant={on ? "primary" : "tertiary"}
                    aria-pressed={on}
                    onClick={() => setWeekdays((current) => (on ? current.filter((value) => value !== day) : [...current, day]))}
                  >
                    {t(`automation.schedule.weekday.${day}`)}
                  </Button>
                );
              })}
            </div>
          </Field>
          <Field label={t("automation.schedule.field.time")}>
            <Input
              type="time"
              style={{ width: 140 }}
              aria-label={t("automation.schedule.field.time")}
              value={time}
              onChange={(event) => setTime(event.target.value)}
            />
          </Field>
          <Field label={t("automation.schedule.field.timezone")} hint={t("automation.schedule.timezoneHint")}>
            <Input
              aria-label={t("automation.schedule.field.timezone")}
              placeholder={t("automation.schedule.serverZone")}
              value={timezone}
              onChange={(event) => setTimezone(event.target.value)}
            />
          </Field>
          {action === "sleep" && (
            <Field label={t("automation.schedule.field.sleep_level")}>
              <OptionSelect
                style={{ width: "100%" }}
                aria-label={t("automation.schedule.field.sleep_level")}
                value={String(level)}
                onChange={value => setLevel(Number(value) as 1 | 2)}
                options={[
                  { value: "1", label: t("automation.level.1") },
                  { value: "2", label: t("automation.level.2") },
                ]}
              />
            </Field>
          )}
          {action === "replicas" && pdRoles.length > 0 && (
            <Field label={t("automation.schedule.field.role")} hint={t("automation.schedule.roleHint")}>
              <OptionSelect
                style={{ width: "100%" }}
                aria-label={t("automation.schedule.field.role")}
                value={role}
                onChange={setRole}
                options={pdRoles.map((item) => ({ value: item.role, label: scheduleRoleName(t, item.role) }))}
              />
            </Field>
          )}
          {action === "replicas" && (
            <Field label={t("automation.schedule.field.replicas")}>
              <NumberInput
                min={bound?.minimum}
                max={bound?.maximum}
                precision={0}
                aria-label={t("automation.schedule.field.replicas")}
                value={replicas}
                onChange={setReplicas}
              />
            </Field>
          )}
          <div className="inline-flex items-center gap-2">
            <Switch checked={enabled} onCheckedChange={setEnabled} labelVisibility="sr-only" label={t("automation.schedule.field.enabled")} />
            <span>{t("automation.schedule.field.enabled")}</span>
          </div>
          {showInvalid && invalid && <Alert type="warning" showIcon message={invalid} />}
          {error && <Alert type="error" showIcon message={error} />}
        </div>
        <DialogFooter>
          <Button variant="tertiary" disabled={saving} onClick={onClose}>{t("detail.cancel")}</Button>
          <Button variant="primary" loading={saving} onClick={() => void save()}>{t("automation.schedule.save")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function Field({ label, hint, children }: { label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div>
      <span className="font-semibold" style={{ display: "block", marginBottom: 4 }}>{label}</span>
      {children}
      {hint && <span className="text-fg-muted" style={{ display: "block", fontSize: 12, marginTop: 2 }}>{hint}</span>}
    </div>
  );
}
