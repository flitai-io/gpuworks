import type { TFunction } from "i18next";
import { APIError } from "../../../apiError";
import { appErrorText } from "../appDisplay";

// A refusal of a run's start in the reader's language. The text of a code is
// common apiError.<CODE>; two codes carry a stable word in their parameters
// that is itself text for the reader, so it is put into words first: the
// reason a named card does not suit the job, and what is wrong with a card
// rule, and where too many runs already wait (instance, platform). The word
// stays in the text when the console does not know it yet.

/** The reasons of APP_JOB_GPUS_INVALID that are about how the cards were given, not their number. */
const GPUS_FORMS = new Set(["both_forms", "rule", "count", "equalize"]);

/** The refusal's text; t is appJobs, tCommon is common. */
export function jobRunErrorText(t: TFunction, tCommon: TFunction, error: unknown): string {
  if (error instanceof APIError) {
    const reason = String(error.params?.reason ?? "");
    if (error.code === "APP_JOB_GPUS_INVALID" && GPUS_FORMS.has(reason)) return t(`runForm.gpusInvalid.${reason}`);
    if (error.code === "APP_JOB_CARD_INELIGIBLE" && reason !== "") {
      const params = { ...error.params, reason: t(`cardReason.${reason}`, { defaultValue: reason }) };
      return appErrorText(tCommon, new APIError(error.code, params, error.fallback, error.status));
    }
    const scope = String(error.params?.scope ?? "");
    if (error.code === "APP_JOB_WAIT_LIMIT" && scope !== "") {
      const params = { ...error.params, scope: t(`form.wait.scope.${scope}`, { defaultValue: scope }) };
      return appErrorText(tCommon, new APIError(error.code, params, error.fallback, error.status));
    }
  }
  return appErrorText(tCommon, error);
}
