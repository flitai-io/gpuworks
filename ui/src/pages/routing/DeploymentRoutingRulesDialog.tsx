import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import { api, type DeploymentRouting, type RoutingJudgement, type RoutingOverride, type RoutingRules } from "../../api";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { message } from "../../ui-kit/feedback";
import RoutingRulesEditor from "./RoutingRulesEditor";
import { DeploymentJudgements } from "./RoutingPreview";
import { replicaName } from "./routingText";

/**
 * Editing the rules one deployment sets for itself. Each rule either
 * follows the platform's (shown, not editable) or is the deployment's own;
 * the slow replica rule is previewed by the server against the deployment's
 * replicas as the gateway measures them now.
 */
export default function DeploymentRoutingRulesDialog({ open, deploymentId, name, routing, onClose, onSaved }: {
  open: boolean;
  deploymentId: number;
  name: string;
  routing: DeploymentRouting;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("routing");
  const { t: tCommon } = useTranslation("common");
  const rules = routing.rules;
  const platform = routing.platform;
  // own is what the deployment sets; a rule that follows shows the
  // platform's instead.
  const [own, setOwn] = useState<RoutingRules | null>(null);
  const [follow, setFollow] = useState({ slowStart: true, slowReplica: true });
  const [judged, setJudged] = useState<RoutingJudgement[] | null>(null);
  const [saving, setSaving] = useState(false);
  useEffect(() => {
    if (!open || !rules) return;
    setOwn({ slow_start: rules.slow_start, slow_replica: rules.slow_replica });
    setFollow({ slowStart: rules.slow_start_source === "platform", slowReplica: rules.slow_replica_source === "platform" });
  }, [open, rules]);
  const value = useMemo<RoutingRules | null>(() => (own && platform ? {
    slow_start: follow.slowStart ? platform.slow_start : own.slow_start,
    slow_replica: follow.slowReplica ? platform.slow_replica : own.slow_replica,
  } : null), [own, platform, follow]);
  const override = useMemo<RoutingOverride>(() => (own ? {
    ...(follow.slowStart ? {} : { slow_start: own.slow_start }),
    ...(follow.slowReplica ? {} : { slow_replica: own.slow_replica }),
  } : {}), [own, follow]);
  useEffect(() => {
    if (!open || !own) return;
    let alive = true;
    const timer = setTimeout(() => {
      api.previewDeploymentRoutingRules(deploymentId, override)
        .then((res) => { if (alive) setJudged(res.replicas); })
        .catch(() => { if (alive) setJudged(null); });
    }, 300);
    return () => { alive = false; clearTimeout(timer); };
  }, [open, deploymentId, override]);
  if (!open || !value || !routing.dictionary) return null;
  const names = new Map((routing.observation?.replicas ?? []).map((r) => [r.instance_uuid, replicaName(r)]));

  const save = async () => {
    setSaving(true);
    try {
      await api.putDeploymentRoutingRules(deploymentId, override);
      message.success(t("dialog.rulesSaved"));
      onSaved();
      onClose();
    } catch (error) {
      message.error(t("settings.saveFailed", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={saving} style={{ width: "min(820px, calc(100vw - 32px))" }} className="flex max-h-[90vh] flex-col gap-4 overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{t("dialog.rulesTitle", { name })}</DialogTitle>
          <DialogDescription>{t("rules.followHint")}</DialogDescription>
        </DialogHeader>
        <RoutingRulesEditor
          value={value}
          onChange={(next) => setOwn((prev) => prev && {
            slow_start: follow.slowStart ? prev.slow_start : next.slow_start,
            slow_replica: follow.slowReplica ? prev.slow_replica : next.slow_replica,
          })}
          dictionary={routing.dictionary}
          disabled={saving}
          follow={{ ...follow, onChange: (rule, on) => setFollow((f) => ({ ...f, [rule]: on })) }}
          slowReplicaPreview={judged && judged.length > 0 ? <DeploymentJudgements replicas={judged} names={names} /> : undefined}
        />
        <DialogFooter>
          <Button variant="secondary" onClick={onClose} disabled={saving}>{t("dialog.cancel")}</Button>
          <Button variant="primary" loading={saving} onClick={() => void save()}>{t("dialog.save")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
