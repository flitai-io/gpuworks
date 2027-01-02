import { useTranslation } from "react-i18next";
import type { ComputeContainer } from "../../computeContainerApi";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Progress } from "../../ui-kit/Progress";
import { formatTime } from "../../i18n/datetime";
import { codeText, moveText, pullText } from "./containerDisplay";

/** What the user has to know before anything else: a failure or stop code, the queue, the idle stop. */
export default function ContainerNotices({ container, onKeep }: { container: ComputeContainer; onKeep: () => void }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const c = container;
  const queue = [
    c.queue_ahead != null ? t("queue.ahead", { count: c.queue_ahead }) : "",
    c.wait_deadline ? t("queue.deadline", { time: formatTime(c.wait_deadline) }) : "",
  ].filter(Boolean).join(" · ");
  return (
    <>
      {c.code && <Notice tone={c.state === "failed" ? "danger" : "warning"} role="alert" title={codeText(tCommon, c.code, c.message)}>{c.move && c.message}</Notice>}
      {c.state === "moving" && c.move && <Notice tone="info" title={moveText(t, c.move)}>{t("move.keepStopped")}</Notice>}
      {c.pull && (
        <Notice tone="info" title={t("pull.title")}>
          <div className="flex flex-col gap-2">
            {c.pull.bytes_total != null && <Progress value={c.pull.bytes_done} max={c.pull.bytes_total} label={t("pull.title")} />}
            <span>{pullText(t, c.pull) || t("pull.noBytes")}</span>
            <span>{t("pull.help")}</span>
          </div>
        </Notice>
      )}
      {c.moving_to && <Notice tone="info" title={t("move.source")} />}
      {c.state === "waiting" && queue && <Notice tone="info" title={queue} />}
      {c.idle_stop_soon && c.idle_stop_at && (
        <Notice tone="warning" title={t("drawer.idleSoon", { time: formatTime(c.idle_stop_at) })}
          action={c.actions.includes("keep") ? <Button variant="secondary" size="sm" onClick={onKeep}>{t("action.keep")}</Button> : undefined} />
      )}
      {c.program_exit_code !== null && (
        <Notice tone={c.program_exit_code === 0 ? "info" : "warning"} title={t("drawer.programEnded", { code: c.program_exit_code })}>{t("drawer.programEndedHelp")}</Notice>
      )}
      {c.unisolated && <Notice tone="warning" title={t("drawer.unisolated")} />}
    </>
  );
}
