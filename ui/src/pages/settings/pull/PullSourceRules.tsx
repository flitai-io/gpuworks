import { useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling, type PullSourceRule } from "../../../api";
import type { ResourceColumn } from "../../../components/resourceTable/ResourceTable";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { message } from "../../../ui-kit/feedback";
import { EntryActions, OrderCell, PullList, RequirementTags, WRAP_CELL } from "./PullList";
import PullRuleDrawer from "./PullRuleDrawer";
import { hostOf, moved, pullErrorText } from "./pullFormat";
import { HelpTip } from "../../../ui-kit/HelpTip";

/**
 * PullSourceRules lists the pull source rules in the order they are tried:
 * which images a rule covers, the alternative addresses a node tries first,
 * whether the image's own registry stays as the last resort, and the nodes it
 * applies to. Whether a registry host has a stored login is shown beside each
 * endpoint; the platform cannot know whether a registry needs one, so it is a
 * neutral fact, not a warning.
 */
export default function PullSourceRules() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const rulesQuery = usePolling(() => api.pullSourceRules(), 0, []);
  const credentialsQuery = usePolling(() => api.credentials(), 0, []);
  const [rules, setRules] = useState<PullSourceRule[]>([]);
  const [editing, setEditing] = useState<PullSourceRule | "new" | null>(null);
  const [ordering, setOrdering] = useState(false);
  const [actionError, setActionError] = useState("");

  useEffect(() => {
    if (rulesQuery.data) setRules(rulesQuery.data.items);
  }, [rulesQuery.data]);

  const loginHosts = useMemo(
    () => (credentialsQuery.data ? new Set(credentialsQuery.data.items.map((item) => hostOf(item.host))) : null),
    [credentialsQuery.data],
  );

  const reorder = async (index: number, delta: number) => {
    const next = moved(rules, index, delta);
    if (next === rules) return;
    setOrdering(true);
    setActionError("");
    try {
      const result = await api.orderPullSourceRules(next.map((rule) => rule.id));
      setRules(result.items);
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    } finally {
      setOrdering(false);
    }
  };

  const remove = async (rule: PullSourceRule) => {
    setActionError("");
    try {
      await api.deletePullSourceRule(rule.id);
      message.success(t("pull.rules.deleted"));
      await rulesQuery.refetch();
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    }
  };

  const columns: ResourceColumn<PullSourceRule>[] = [
    {
      key: "order", title: t("pull.rules.order"), width: 120,
      render: (_: unknown, rule, index) => (
        <OrderCell
          position={index + 1}
          first={index === 0}
          last={index === rules.length - 1}
          busy={ordering}
          upLabel={t("pull.rules.moveUp", { match: rule.match })}
          downLabel={t("pull.rules.moveDown", { match: rule.match })}
          onMove={(delta) => void reorder(index, delta)}
        />
      ),
    },
    {
      key: "kind", title: t("pull.rules.type"), width: 120,
      render: (kind: PullSourceRule["kind"]) => <Badge size="sm" color={kind === "url" ? "indigo" : "gray"}>{kind === "url" ? t("pull.rules.kindUrl") : t("pull.rules.kindImage")}</Badge>,
    },
    {
      key: "match", title: t("pull.rules.match"), width: 220, className: WRAP_CELL,
      render: (match: string, rule) => (
        <span className="flex flex-col items-start gap-0.5">
          <code className="font-mono text-body">{match}</code>
          {rule.kind === "url" && rule.control_plane && <Badge size="sm">{t("pull.rules.controlPlaneMark")}</Badge>}
          {rule.note && <span className="text-fg-muted">{rule.note}</span>}
        </span>
      ),
    },
    {
      key: "endpoints", title: t("pull.rules.endpoints"), width: 280, className: WRAP_CELL,
      render: (endpoints: string[]) =>
        endpoints.length === 0 ? <span className="text-fg-muted">{t("pull.rules.noEndpoints")}</span> : (
          <ol className="list-decimal pl-5">
            {endpoints.map((endpoint) => <li key={endpoint}><code className="font-mono text-body">{endpoint}</code></li>)}
          </ol>
        ),
    },
    {
      key: "allow_upstream", title: t("pull.rules.upstream"), width: 130,
      render: (allow: boolean) => (allow ? <Badge size="sm">{t("pull.rules.upstreamAllowed")}</Badge> : <Badge size="sm" color="orange">{t("pull.rules.upstreamOff")}</Badge>),
    },
    {
      key: "nodes", title: t("pull.rules.nodes"), width: 200, className: WRAP_CELL,
      render: (_: unknown, rule) => (
        <span className="flex flex-col gap-1">
          <RequirementTags requirements={rule.node_requirements} all={t("pull.rules.allNodes")} />
          <span className="text-fg-muted">{t("pull.rules.matchedNodes", { count: rule.matched_nodes })}</span>
        </span>
      ),
    },
    {
      key: "credentials", title: t("pull.rules.credentials"), width: 240, className: WRAP_CELL,
      render: (_: unknown, rule) => {
        const hosts = [...new Set(rule.endpoints.map(hostOf).filter(Boolean))];
        if (!loginHosts || hosts.length === 0) return <span className="text-fg-muted">—</span>;
        return (
          <span className="flex flex-col gap-0.5">
            {hosts.map((host) => (
              <span key={host}>
                <span className="text-fg-muted">{host}: </span>
                {loginHosts.has(host) ? <Badge size="sm" color="blue">{t("pull.rules.credentialsSet")}</Badge> : <Badge size="sm">{t("pull.rules.credentialsNone")}</Badge>}
              </span>
            ))}
          </span>
        );
      },
    },
    {
      key: "actions", role: "actions", title: t("pull.rules.actions"), width: 100,
      render: (_: unknown, rule) => (
        <EntryActions
          onEdit={() => setEditing(rule)}
          deleteLabel={t("pull.rules.deleteRule", { match: rule.match })}
          confirmTitle={t("pull.rules.deleteConfirm")}
          confirmBody={t("pull.rules.deleteConfirmBody")}
          onDelete={() => remove(rule)}
        />
      ),
    },
  ];

  return (
    <div className="flex flex-col gap-3">
      <p className="text-body text-fg-muted">{t("pull.rules.intro")} <HelpTip content={t("pull.rules.introHelp")} /></p>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <span className="text-body text-fg-muted">{t("pull.rules.orderHint")}</span>
        <Button leadingIcon={ConsoleIcon.add} onClick={() => setEditing("new")}>{t("pull.rules.new")}</Button>
      </div>
      <PullList<PullSourceRule>
        tableId="pull-source-rules"
        label={t("pull.rules.tableLabel")}
        empty={t("pull.rules.empty")}
        columns={columns}
        data={rules}
        query={rulesQuery}
        actionError={actionError}
        onDismissError={() => setActionError("")}
      />
      {editing && (
        <PullRuleDrawer
          rule={editing === "new" ? null : editing}
          onClose={() => setEditing(null)}
          onSaved={() => {
            setEditing(null);
            message.success(t("pull.rules.saved"));
            void rulesQuery.refetch();
          }}
        />
      )}
    </div>
  );
}
