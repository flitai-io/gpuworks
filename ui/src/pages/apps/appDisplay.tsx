import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Notice } from "../../ui-kit/Notice";
import { Progress } from "../../ui-kit/Progress";
import { apiErrorText, storedFailureText } from "../../apiError";
import { localizedText } from "../../i18n/localizedText";
import type { AppInstance, AppProbe, AppText } from "../../appsApi";

// How each instance state reads; a state the console does not know shows as written.
const STATE_TONES: Record<string, BadgeStatus> = {
  pending: "neutral",
  node_offline: "warning",
  pulling: "info",
  starting: "info",
  running: "success",
  stopped: "neutral",
  failed: "danger",
  removing: "warning",
  jobs_only: "neutral",
};

/** An app string in the reader's language, else the fallback (the app's or instance's name). */
export function appText(language: string, text: AppText | null | undefined, fallback = ""): string {
  return (text && localizedText({ en: text.en, zh: text.zh }, language)) || fallback;
}

/** appText bound to the console's language. */
export function useAppText(): (text: AppText | null | undefined, fallback?: string) => string {
  const { i18n } = useTranslation();
  return (text, fallback) => appText(i18n.language, text, fallback);
}

/** The pull progress in percent while pulling, else undefined. */
export function pullPercent(instance: Pick<AppInstance, "state" | "progress">): number | undefined {
  if (instance.state !== "pulling") return undefined;
  return Math.max(0, Math.min(100, Math.round((instance.progress ?? 0) * 100)));
}

export function appStateText(t: TFunction, state: string): string {
  // jobs_only is the jobs' word (appJobs namespace); the others are the apps'.
  return t(`state.${state}`, { ns: "apps", defaultValue: t(`instanceStates.${state}`, { ns: "appJobs", defaultValue: state }) });
}

/** The instance's state; while pulling it carries the percentage. */
export function AppStateBadge({ instance }: { instance: Pick<AppInstance, "state" | "progress"> }) {
  const { t } = useTranslation("apps");
  const percent = pullPercent(instance);
  const text = percent === undefined ? appStateText(t, instance.state) : t("pullingPercent", { percent });
  return <Badge status={STATE_TONES[instance.state] ?? "neutral"}>{text}</Badge>;
}

/** A failure code in the reader's language (common apiError.*), else the node's message. */
export function appFailureText(t: TFunction, instance: Pick<AppInstance, "code" | "message">): string {
  if (!instance.code) return instance.message ?? "";
  // An instance's failure carries a code and no parameters: a code whose API
  // text needs parameters has a stored text, or an instance text, of its own.
  const common = storedFailureText((key, options) => t(key, { ns: "common", ...options }), { code: instance.code, message: instance.message ?? "" });
  return t(`instanceFailure.${instance.code}`, { ns: "apps", defaultValue: common });
}

/** What a starting instance is doing, in the reader's language; "" when it is not starting. */
export function appStepText(t: TFunction, instance: Pick<AppInstance, "state" | "step">): string {
  if (instance.state !== "starting" || !instance.step) return "";
  return t(`step.${instance.step}`, { ns: "apps", defaultValue: instance.step });
}

/** The probe's lines: what it asks, what it saw last, and the server's hint about it. */
export function AppProbeFacts({ probe }: { probe: AppProbe }) {
  const { t } = useTranslation("apps");
  let seen: string;
  if (probe.status > 0) seen = t("probe.status", { status: probe.status });
  else if (probe.error) seen = t(`probe.error.${probe.error}`, { defaultValue: probe.error });
  else seen = t("probe.none");
  return (
    <div className="flex flex-col gap-1">
      <span>{probe.path ? t("probe.target", { path: probe.path, port: probe.port }) : t("probe.targetPort", { port: probe.port })}</span>
      <span>{seen}</span>
      {probe.hint && <span className="text-fg-default">{t(`probe.hint.${probe.hint}`, { defaultValue: "" })}</span>}
    </div>
  );
}

/** What a starting instance is doing; while it waits for its health path, what the probe saw. */
export function AppStarting({ instance }: { instance: Pick<AppInstance, "state" | "step" | "probe"> }) {
  const { t } = useTranslation("apps");
  const step = appStepText(t, instance);
  if (!step) return null;
  return (
    <div className="flex flex-col gap-1 text-label text-fg-muted" role="status">
      <span>{step}</span>
      {instance.probe && <AppProbeFacts probe={instance.probe} />}
    </div>
  );
}

/** Why the instance failed: the code's text, the node's detail when it adds something, what the probe saw, and the code. */
export function AppFailure({ instance }: { instance: Pick<AppInstance, "state" | "code" | "message"> & { probe?: AppProbe | null } }) {
  const { t } = useTranslation("apps");
  if (instance.state !== "failed" && !instance.code) return null;
  const text = appFailureText(t, instance) || appStateText(t, "failed");
  const detail = instance.message && instance.message !== text ? instance.message : undefined;
  return (
    <Notice tone="danger" title={text}>
      {(detail || instance.code || instance.probe) && (
        <div className="flex flex-col gap-1">
          {instance.probe && <AppProbeFacts probe={instance.probe} />}
          {detail && <span className="break-words">{detail}</span>}
          {instance.code && <code>{instance.code}</code>}
        </div>
      )}
    </Notice>
  );
}

/** The image pull's progress bar while pulling. */
export function AppPullProgress({ instance }: { instance: Pick<AppInstance, "state" | "progress"> }) {
  const { t } = useTranslation("apps");
  const percent = pullPercent(instance);
  if (percent === undefined) return null;
  return <Progress value={percent} label={t("details.pullProgress")} />;
}

/** A failed request as text: a product error in the reader's language, else its message. */
export function appErrorText(t: TFunction, error: unknown): string {
  return apiErrorText((key, options) => t(key, { ns: "common", ...options }), error);
}

/** Where the app file format is documented, in the reader's language. */
export function appFormatDocsURL(language: string): string {
  return language.toLowerCase().startsWith("zh")
    ? "https://gpuworks.zstack.ai/docs/reference/app-format/"
    : "https://gpuworks.zstack.ai/docs/en/reference/app-format/";
}

/** Where the app's documentation lives, in the reader's language. */
export function appsDocsURL(language: string): string {
  return language.toLowerCase().startsWith("zh")
    ? "https://gpuworks.zstack.ai/docs/how-to/run-apps/"
    : "https://gpuworks.zstack.ai/docs/en/how-to/run-apps/";
}
