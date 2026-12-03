import type { TFunction } from "i18next";
import { APIError } from "../../../apiError";
import { appErrorText } from "../appDisplay";

// A refusal of a run's start in the reader's language. The text of a code is
// common apiError.<CODE>; some codes carry a stable word in their parameters
// that is itself text for the reader, so it is put into words first: the
// reason a named card does not suit the job, what is wrong with a card rule,
// where too many runs already wait (instance, platform), and the reasons of
// REASON_WORDS. The word stays in the text when the console does not know it
// yet.

/**
 * Codes whose reason parameter is a stable word of the server's, and the
 * appJobs key that puts each word into words: why a node cannot take the
 * run, why a card is not idle, why a node cannot read a model (the model
 * library's location reason), why the nodes share no compute network.
 */
const REASON_WORDS: Record<string, string> = {
  APP_JOB_NODE_INELIGIBLE: "nodeReason",
  APP_JOB_CARD_BUSY: "cardBusyReason",
  APP_JOB_MODEL_NOT_PRESENT: "modelReason",
  APP_JOB_COMPUTE_GROUP: "computeGroupReason",
};

/** The params of a refusal with its reason word put into words (t is appJobs); the word stays when the console does not know it. */
export function reasonInWords(t: TFunction, code: string, params: Record<string, unknown> | undefined): Record<string, unknown> {
  const key = REASON_WORDS[code];
  const reason = String(params?.reason ?? "");
  if (!key || reason === "") return { ...params };
  return { ...params, reason: t(`${key}.${reason}`, { ns: "appJobs", defaultValue: reason }) };
}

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
    if (REASON_WORDS[error.code]) {
      return appErrorText(tCommon, new APIError(error.code, reasonInWords(t, error.code, error.params), error.fallback, error.status));
    }
  }
  return appErrorText(tCommon, error);
}
