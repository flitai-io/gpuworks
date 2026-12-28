import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { usePolling, type Deployment } from "../../api";
import { yieldPolicyApi, type YieldPolicyDictionary, type YieldPolicyName } from "../../yieldPolicyApi";
import { APIError, apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger } from "../../ui-kit/Select";
import { useDisabled } from "../../ui-kit/DisabledScope";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { LoadingRows } from "../analytics/Loading";
import YieldPolicyFields from "./YieldPolicyFields";
import {
  draftEqual,
  draftErrors,
  draftOfParams,
  draftOfPolicy,
  modifiedFields,
  requestOfDraft,
  savedPolicy,
  applicable,
  type YieldDraft,
} from "./model";

// A refusal in the user's language. The server's invalid-field refusal is worded
// with the editor's own field names and the range; the rest go through the
// shared product error texts.
function refusalText(
  t: (key: string, options?: Record<string, unknown>) => string,
  tCommon: (key: string, options: Record<string, unknown>) => string,
  error: unknown,
): string {
  if (error instanceof APIError && error.code === "YIELD_POLICY_INVALID") {
    const params = error.params ?? {};
    const reason = String(params.reason ?? "");
    const field = String(params.field ?? "");
    if (["invalid_value", "out_of_range", "required"].includes(reason)) {
      return t(`yieldPolicy.error.${reason}`, {
        field: t(`yieldPolicy.field.${field}`, { defaultValue: field }),
        minimum: params.minimum ?? "",
        maximum: params.maximum ?? "",
      });
    }
  }
  return apiErrorText(tCommon, error);
}

// The editor's own wording of the two refusals it meets most; any other code
// reads as the server's product error.
const refusalKeys: Record<string, string> = {
  SLEEP_NOT_ENABLED: "yieldPolicy.notSleepable",
  YIELD_POLICY_SHAPE: "yieldPolicy.singleNodeOnly",
};

// yieldRefusalText words why the server lets the deployment hold no policy but
// never; "" when it may hold one.
export function yieldRefusalText(
  t: (key: string, options?: Record<string, unknown>) => string,
  tCommon: (key: string, options?: Record<string, unknown>) => string,
  dep: Pick<Deployment, "engine" | "yield_policy_eligible">,
): string {
  const eligible = dep.yield_policy_eligible;
  if (!eligible || eligible.ok) return "";
  const reason = eligible.reason ?? "";
  const key = refusalKeys[reason];
  return key ? t(key) : tCommon(`apiError.${reason}`, { engine: dep.engine, defaultValue: reason });
}

// YieldPolicyEditor sets how the deployment shares its GPUs with the others on
// them: one yield policy and the parameters that apply to it. Which policies
// and parameters there are, their defaults and bounds come from the server's
// dictionary, which the editor waits for. The scheduling policy card keys it
// by what is saved, so it restarts from that. A policy other than never needs a
// deployment the server marks eligible (yield_policy_eligible), and the editor
// shows the server's reason when it does not; a deployment that kept one it
// can no longer have can still go back (choose never).
export default function YieldPolicyEditor({ dep, onChanged }: { dep: Deployment; onChanged: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const dictionary = usePolling(yieldPolicyApi.dictionary, 0);
  const refusal = yieldRefusalText(t, tCommon, dep);
  return (
    <section aria-label={t("yieldPolicy.title")}>
      <p className="m-0 text-label text-fg-muted">{t("yieldPolicy.hint")}</p>
      {refusal && <Notice className="mt-2" title={refusal} />}
      {dictionary.data ? (
        <YieldPolicyForm dep={dep} dictionary={dictionary.data} onChanged={onChanged} />
      ) : dictionary.error ? (
        <Notice
          tone="danger"
          role="alert"
          className="mt-3"
          title={t("yieldPolicy.dictionary.failed", { detail: dictionary.error.message })}
          action={<Button variant="tertiary" size="sm" onClick={() => void dictionary.refetch()}>{t("yieldPolicy.dictionary.retry")}</Button>}
        />
      ) : (
        <div className="mt-3" role="status" aria-label={t("yieldPolicy.dictionary.loading")}>
          <LoadingRows rows={3} />
        </div>
      )}
    </section>
  );
}

function YieldPolicyForm({ dep, dictionary, onChanged }: { dep: Deployment; dictionary: YieldPolicyDictionary; onChanged: () => void }) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const saved = useMemo(() => savedPolicy(dep), [dep]);
  const [draft, setDraft] = useState<YieldDraft>(() => draftOfParams(saved));
  const [busy, setBusy] = useState(false);
  const [refused, setRefused] = useState<string | null>(null);
  const locked = useDisabled(busy);
  const [choosing, setChoosing] = useState(false);
  // Locked while its list is open: the list goes, and does not come back by itself.
  if (locked && choosing) setChoosing(false);
  const yields = dep.yield_policy_eligible?.ok === true;

  const applies = applicable(dictionary, draft);
  const errors = draftErrors(dictionary, draft);
  const modified = modifiedFields(dictionary, draft);
  const dirty = !draftEqual(dictionary, draft, saved);
  const change = (next: YieldDraft) => {
    setRefused(null);
    setDraft(next);
  };

  const save = async () => {
    setBusy(true);
    setRefused(null);
    let answer;
    try {
      answer = await yieldPolicyApi.set(dep.id, requestOfDraft(dictionary, draft));
    } catch (error) {
      setRefused(refusalText(t, tCommon, error));
      return;
    } finally {
      setBusy(false);
    }
    message.success(t("yieldPolicy.saved"));
    if (answer.idle_neighbours && answer.idle_neighbours.length > 0) {
      message.warning({ content: t("yieldPolicy.idleNeighbours", { names: answer.idle_neighbours.join(t("yieldPolicy.nameSeparator")) }), duration: 12 });
    }
    onChanged();
  };

  return (
    <>
      <div role="group" aria-label={t("yieldPolicy.policyLabel")} className="mt-3">
        <span className="mb-1 block font-semibold text-fg-default">{t("yieldPolicy.policyLabel")}</span>
        {/* The list explains each policy; the closed field holds its name alone, the explanation being under it. */}
        <Select value={draft.policy} onValueChange={(policy) => change(draftOfPolicy(dictionary, policy as YieldPolicyName))} disabled={locked} size="sm" open={choosing} onOpenChange={setChoosing}>
          <SelectTrigger aria-label={t("yieldPolicy.policyLabel")} wrapperClassName="w-[360px] max-w-full" className="w-full min-w-0" />
          <SelectContent className="w-max max-w-[min(92vw,44rem)]">
            {dictionary.policies.map(({ policy }) => (
              <SelectItem key={policy} value={policy} label={t(`yieldPolicy.policy.name.${policy}`)} disabled={!yields && policy !== "never"}>
                {`${t(`yieldPolicy.policy.name.${policy}`)} - ${t(`yieldPolicy.policy.description.${policy}`)}`}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <span className="mt-1 block text-label text-fg-muted">{t(`yieldPolicy.policy.description.${draft.policy}`)}</span>
      </div>

      <YieldPolicyFields dictionary={dictionary} draft={draft} errors={errors} modified={modified} busy={busy} onChange={change} />

      {refused && <Notice tone="danger" role="alert" className="mt-3" title={t("yieldPolicy.saveFailed", { detail: refused })} />}
      <div className="mt-3 flex flex-wrap gap-2">
        <Button size="sm" loading={busy} disabled={locked || !dirty || errors.length > 0} onClick={() => void save()}>
          {t("automation.save")}
        </Button>
        {applies.size > 0 && (
          <Button variant="tertiary" size="sm" disabled={locked || modified.size === 0} onClick={() => change(draftOfPolicy(dictionary, draft.policy))}>
            {t("yieldPolicy.restoreDefaults")}
          </Button>
        )}
      </div>
    </>
  );
}
