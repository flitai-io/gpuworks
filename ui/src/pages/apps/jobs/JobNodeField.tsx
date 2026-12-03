import { useId } from "react";
import { useTranslation } from "react-i18next";
import { Notice } from "../../../ui-kit/Notice";
import type { AppJobNodeOption, AppJobOptions } from "../../../appJobsApi";
import { useAppText } from "../appDisplay";
import { usableCards } from "./jobGpuChoice";
import { nodeReasonText } from "./jobNodeReason";

function NodeChoice({ node, options, checked, onSelect, disabled, name }: {
  node: AppJobNodeOption; options: AppJobOptions; checked: boolean; onSelect: () => void; disabled: boolean; name: string;
}) {
  const { t } = useTranslation("appJobs");
  const text = useAppText();
  const id = useId();
  return (
    <li className="flex items-start gap-2">
      <input id={id} type="radio" name={name} className="mt-1" checked={checked} disabled={disabled || !node.eligible}
        onChange={onSelect} aria-describedby={`${id}-facts`} />
      <label htmlFor={id} className="flex min-w-0 flex-col">
        <span className="font-medium">{node.node_name || node.node_uuid}</span>
        <span id={`${id}-facts`} className={node.eligible ? "text-label text-fg-muted" : "text-label text-fg-warning"}>
          {node.eligible ? t("runForm.nodeCards", { count: usableCards(node).length }) : nodeReasonText(t, text, options, node)}
        </span>
      </label>
    </li>
  );
}

/**
 * JobNodeField is the node of a single-node run: every node the server
 * listed, one that cannot take the run disabled with the server's reason
 * (for a chosen model the node cannot read, the parameters it names).
 */
export default function JobNodeField({ options, node, onSelect, disabled, error }: {
  options: AppJobOptions;
  node: string;
  onSelect: (uuid: string) => void;
  disabled: boolean;
  error?: string;
}) {
  const { t } = useTranslation("appJobs");
  const name = useId();
  return (
    <fieldset className="flex flex-col gap-2" aria-describedby={error ? `${name}-error` : undefined}>
      <legend className="mb-2 font-semibold">{t("runForm.node")}</legend>
      {options.nodes.length === 0 ? (
        <Notice tone="warning" title={t("runForm.noNodes")} />
      ) : (
        <ul className="flex flex-col gap-2">
          {options.nodes.map((n) => (
            <NodeChoice key={n.node_uuid} node={n} options={options} name={name} disabled={disabled} checked={n.node_uuid === node}
              onSelect={() => onSelect(n.node_uuid)} />
          ))}
        </ul>
      )}
      {error && <span id={`${name}-error`} role="alert" className="text-label text-fg-danger">{error}</span>}
    </fieldset>
  );
}
