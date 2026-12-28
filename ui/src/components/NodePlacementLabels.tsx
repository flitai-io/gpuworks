import { useMemo } from "react";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import { api, usePolling, type Node, type NodeFilter } from "../api";
import { apiErrorText } from "../apiError";
import { nodeLabelPicks, parseNodeLabelPicks, placementLabelsError } from "../nodes/nodeRequirements";
import { useNodeFacets } from "../nodes/useNodeFacets";
import { MultiSelect } from "../ui-kit/MultiSelect";
import { Notice } from "../ui-kit/Notice";

// matchedNames names the first few matching nodes; a pool of a thousand is
// a count, not a sentence.
export const NAMED_MATCHES = 5;
export function matchedNames(nodes: Node[], total = nodes.length): string {
  const names = nodes.slice(0, NAMED_MATCHES).map((node) => node.hostname || node.uuid).join(", ");
  return total > NAMED_MATCHES ? `${names}, …` : names;
}

/**
 * NodePlacementLabels picks the written labels a deployment's nodes must
 * carry, among the nodes `scope` describes. The choices and the matching
 * nodes come from the server - the label values the scope's nodes carry
 * (GET /nodes/facets) and one page of the nodes that carry the picked ones
 * (GET /nodes?label=…) - so the form never reads the whole fleet.
 */
export default function NodePlacementLabels({ scope }: { scope: NodeFilter }) {
  const { t } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const form = useDeployFormInstance();
  const rawLabels = useDeployWatch("node_labels", { form, preserve: true });
  const facets = useNodeFacets(scope);
  const picks = useMemo(() => nodeLabelPicks(rawLabels), [rawLabels]);
  const parsed = useMemo(() => parseNodeLabelPicks(picks), [picks]);
  const hasInvalid = parsed.invalid.length > 0 || parsed.duplicateKeys.length > 0;
  const validPicks = useMemo(
    () => (hasInvalid ? [] : Object.entries(parsed.labels).map(([key, value]) => `${key}=${value}`)),
    [hasInvalid, parsed.labels],
  );
  const scopeKey = JSON.stringify(scope);
  const matches = usePolling(
    () => (!hasInvalid && validPicks.length
      ? api.nodesPage({ page: 1, page_size: NAMED_MATCHES, ...scope, label: [...(scope.label ?? []), ...validPicks] })
      : Promise.resolve(null)),
    0,
    [scopeKey, hasInvalid, validPicks.join("\n")],
  );
  const rules = useMemo(() => [{
    validator: (_rule: unknown, value: unknown) => {
      const msg = placementLabelsError(value, t);
      if (msg) throw new Error(msg);
    },
  }], [t]);
  const options = (facets.data?.labels ?? []).flatMap(({ key, values }) => values.map(({ value }) => `${key}=${value}`));
  const total = matches.data?.total ?? 0;
  return <>
    <DeployField
      name="node_labels"
      label={t("labels.placement")}
      extra={t("labels.placementHelp")}
      rules={rules}
      getValueProps={(value) => ({ value: nodeLabelPicks(value) })}
    >
      <MultiSelect
        allowCreate
        loading={facets.loading}
        options={options.map((value) => ({ value, label: value }))}
        placeholder={t("labels.placeholder")}
      />
    </DeployField>
    {!hasInvalid && validPicks.length > 0 && matches.error && <Notice tone="danger" title={apiErrorText(tCommon, matches.error)} />}
    {!hasInvalid && validPicks.length > 0 && !matches.error && matches.data && (total === 0
      ? <Notice tone="danger" title={t("labels.noMatch")} />
      : <p className="mb-3 text-body text-fg-muted">{t("labels.matches", { count: total, nodes: matchedNames(matches.data.items, total) })}</p>)}
  </>;
}
