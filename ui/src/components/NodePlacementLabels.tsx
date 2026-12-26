import { useDeployFormInstance, useDeployWatch, DeployField } from "../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import { api, usePolling, type Node, type NodeFilter } from "../api";
import { apiErrorText } from "../apiError";
import { useNodeFacets } from "../nodes/useNodeFacets";
import { MultiSelect } from "../ui-kit/MultiSelect";
import { Notice } from "../ui-kit/Notice";

function toLabels(values: string[]): Record<string, string> {
  return Object.fromEntries(values.map((value) => {
    const split = value.indexOf("=");
    return split < 0 ? [value, ""] : [value.slice(0, split), value.slice(split + 1)];
  }));
}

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
  const labels = useDeployWatch("node_labels", { form, preserve: true }) as Record<string, string> | undefined;
  const facets = useNodeFacets(scope);
  const picked = Object.entries(labels ?? {}).map(([key, value]) => `${key}=${value}`);
  const scopeKey = JSON.stringify(scope);
  const matches = usePolling(
    () => (picked.length ? api.nodesPage({ page: 1, page_size: NAMED_MATCHES, ...scope, label: [...(scope.label ?? []), ...picked] }) : Promise.resolve(null)),
    0,
    [scopeKey, picked.join("\n")],
  );
  const options = (facets.data?.labels ?? []).flatMap(({ key, values }) => values.map(({ value }) => `${key}=${value}`));
  const total = matches.data?.total ?? 0;
  return <>
    <DeployField
      name="node_labels"
      label={t("labels.placement")}
      extra={t("labels.placementHelp")}
      getValueProps={(value: Record<string, string> | undefined) => ({ value: Object.entries(value ?? {}).map(([key, val]) => `${key}=${val}`) })}
      normalize={values => toLabels(values as string[])}
    >
      <MultiSelect
        allowCreate
        loading={facets.loading}
        options={options.map((value) => ({ value, label: value }))}
        placeholder={t("labels.placeholder")}
      />
    </DeployField>
    {picked.length > 0 && matches.error && <Notice tone="danger" title={apiErrorText(tCommon, matches.error)} />}
    {picked.length > 0 && !matches.error && matches.data && (total === 0
      ? <Notice tone="danger" title={t("labels.noMatch")} />
      : <p className="mb-3 text-body text-fg-muted">{t("labels.matches", { count: total, nodes: matchedNames(matches.data.items, total) })}</p>)}
  </>;
}
