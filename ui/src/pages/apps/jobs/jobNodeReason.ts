import type { TFunction } from "i18next";
import type { AppJobNodeOption, AppJobOptions } from "../../../appJobsApi";
import type { AppText } from "../../../appsApi";

/**
 * Why a node cannot take the run, in the reader's language: the server's
 * reason, and for "model" the model parameters whose chosen model the node
 * cannot read (missing_models), by their titles. t is appJobs; text puts an
 * app's text into the reader's language.
 */
export function nodeReasonText(t: TFunction, text: (value: AppText, fallback?: string) => string,
  options: Pick<AppJobOptions, "model_params" | "job">, node: AppJobNodeOption): string {
  if (node.reason === "model" && node.missing_models.length > 0) {
    const names = node.missing_models.map((param) => {
      const title = options.model_params.find((m) => m.param === param)?.title ?? options.job.params.find((p) => p.name === param)?.title;
      return title ? text(title, param) : param;
    });
    return t("form.model.nodeMissing", { params: names.join(", ") });
  }
  return t(`nodeReason.${node.reason}`, { defaultValue: node.reason });
}
