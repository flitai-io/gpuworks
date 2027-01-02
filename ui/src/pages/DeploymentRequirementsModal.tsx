import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter } from "../components/ui/dialog";
import { MultiSelect } from "../ui-kit/MultiSelect";
import { RadioGroupItem, RadioGroup } from "../components/ui/radio-group";
import { message } from "../ui-kit/feedback";
import { useDeployForm, useDeployWatch, DeployField, DeployForm as DeploymentForm } from "../ui-kit/form/DeployForm";
import { Alert, Tag } from "../pages/DeploymentControls";
import { Button } from "../components/ui/button";
import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";

import { api, usePolling, type Deployment } from "../api";
import { apiErrorText } from "../apiError";
import SystemLabelConditions, { systemConditionsToRequirements } from "../components/SystemLabelConditions";
import { systemLabelValue } from "../components/SystemLabelTags";
import NodePicker from "../nodes/NodePicker";
import { requirementPicks, requirementPicksError } from "../nodes/nodeRequirements";
import { useNodeFacets } from "../nodes/useNodeFacets";
import { HelpTip } from "../ui-kit/HelpTip";

const NODE_KEY = "gpuworks.ai/node";
const VENDOR_KEY = "gpuworks.ai/vendor";
const SYSTEM_PREFIX = "gpuworks.ai/";
const LABEL_SEPARATORS = [","];

type Values = {
  nodes: string[];
  system_conditions: string[];
  label_conditions: string[];
  placement_strategy: string;
};

// splitRequirements spreads stored requirements over the form's controls:
// the node list, the hardware and network picks (system labels), and the
// written-label picks. The vendor is not a control - it cannot change.
export function splitRequirements(reqs: Record<string, string[]> = {}): Omit<Values, "placement_strategy"> {
  const out: Omit<Values, "placement_strategy"> = { nodes: [], system_conditions: [], label_conditions: [] };
  for (const [key, values] of Object.entries(reqs)) {
    if (key === VENDOR_KEY) continue;
    if (key === NODE_KEY) out.nodes = [...values];
    else if (key.startsWith(SYSTEM_PREFIX)) out.system_conditions.push(...values.map((value) => `${key}=${value}`));
    else out.label_conditions.push(...values.map((value) => `${key}=${value}`));
  }
  return out;
}

// joinRequirements is the request body's node_requirements: the controls'
// picks merged, values of one key being alternatives. The vendor is left
// out; the server keeps it. Malformed picks throw instead of being dropped.
export function joinRequirements(values: Omit<Values, "placement_strategy">): Record<string, string[]> {
  const { requirements, invalid } = systemConditionsToRequirements([...(values.system_conditions ?? []), ...(values.label_conditions ?? [])]);
  if (invalid.length > 0) throw new Error(`Invalid node label requirement: ${invalid.join(", ")}`);
  const out = { ...requirements };
  if ((values.nodes ?? []).length > 0) out[NODE_KEY] = [...values.nodes];
  return out;
}

// EditRequirementsButton opens the editor for where a single-node
// deployment's replicas may run. The server is the authority on whether the
// result can ever run a replica; the count here is the live match only.
export function EditRequirementsButton({ dep, onChanged }: { dep: Deployment; onChanged: (dep: Deployment) => void }) {
  const { t } = useTranslation("deployments");
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="tertiary" size="xs" disabled={dep.desired_state === "deleting"} onClick={() => setOpen(true)}>
        {t("detail.placement.edit.open")}
      </Button>
      {open && <RequirementsModal
        key={dep.id}
        dep={dep}
        onClose={() => setOpen(false)}
        onChanged={(next) => { setOpen(false); onChanged(next); }}
      />}
    </>
  );
}

function RequirementsModal({ dep, onClose, onChanged }: { dep: Deployment; onClose: () => void; onChanged: (dep: Deployment) => void }) {
  const { t } = useTranslation("deployments");
  const { t: tNodes } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const initial = useMemo(() => ({ ...splitRequirements(dep.node_requirements), placement_strategy: dep.placement_strategy || "spread" }), [dep]);
  const form = useDeployForm(initial);
  const watched = useDeployWatch([], form) as Values | undefined;
  const vendor = dep.node_requirements?.[VENDOR_KEY]?.[0];
  const vendorLabel = dep.node_requirement_labels?.find((label) => label.key === VENDOR_KEY);
  // The choices and the live match count are the server's: the nodes of the
  // deployment's vendor, what they carry, and how many satisfy the
  // requirements as placement matches them.
  const sameVendor = useMemo(() => ({ label: vendor ? [`${VENDOR_KEY}=${vendor}`] : [] }), [vendor]);
  const facets = useNodeFacets(sameVendor);
  const current = watched ?? initial;
  const parsed = systemConditionsToRequirements([...(current.system_conditions ?? []), ...(current.label_conditions ?? [])]);
  const hasInvalid = parsed.invalid.length > 0;
  const reqs = { ...parsed.requirements, ...((current.nodes ?? []).length > 0 ? { [NODE_KEY]: [...current.nodes] } : {}) };
  const reqPairs = requirementPicks(reqs);
  const match = usePolling(
    () => (hasInvalid ? Promise.resolve(null) : api.nodesPage({ page: 1, page_size: 1, label: [...sameVendor.label, ...reqPairs] })),
    0,
    [vendor, hasInvalid, reqPairs.join("\n")],
  );
  const matching = match.data?.total ?? 0;
  const labelOptions = useMemo(
    () => (facets.data?.labels ?? []).flatMap(({ key, values }) => values.map(({ value }) => `${key}=${value}`)).map((value) => ({ value, label: value })),
    [facets.data],
  );
  const labelRules = useMemo(() => [{
    validator: (_rule: unknown, value: unknown) => {
      const msg = requirementPicksError(value, tNodes);
      if (msg) throw new Error(msg);
    },
  }], [tNodes]);

  const save = async () => {
    let values: Values;
    try {
      values = (await form.validateFields()) as Values;
    } catch {
      return;
    }
    setSaving(true);
    setError("");
    try {
      const next = await api.setDeploymentRequirements(dep.id, { node_requirements: joinRequirements(values), placement_strategy: values.placement_strategy });
      message.success(t("detail.placement.edit.saved"));
      onChanged(next);
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open={true} onOpenChange={next => { if (!next && !saving) onClose(); }} disablePointerDismissal={saving}>
      <DialogContent nestedBackdrop className="flex flex-col"
        closeButtonLabel={t("common:actions.close")}
        closeButtonDisabled={saving}
        style={{ width: "min(640px, calc(100vw - 2rem))", maxWidth: "calc(100vw - 2rem)" }}
      >
        <DialogHeader><DialogTitle>{t("detail.placement.edit.title")}</DialogTitle></DialogHeader>
        <div data-slot="dialog-body" className="relative min-h-0 flex-1 overflow-y-auto">
          <div className="grid gap-4">
      <p className="text-fg-muted">{t("detail.placement.edit.intro")}</p>
      <DeploymentForm form={form}>
        {vendor && (
          <DeployField label={t("detail.placement.edit.vendor")} extra={t("detail.placement.edit.vendorFixed")}>
            <Tag>{vendorLabel ? systemLabelValue(vendorLabel, tNodes) : vendor}</Tag>
          </DeployField>
        )}
        <DeployField
          name="nodes"
          label={t("detail.placement.edit.nodes")}
          extra={<span className="inline-flex items-center gap-1">{t("detail.placement.edit.nodesHint")}<HelpTip content={t("detail.placement.edit.nodesHelp")} /></span>}
        >
          <NodePicker
            mode="multiple"
            allowClear
            filter={sameVendor}
            placeholder={t("detail.placement.edit.nodesPlaceholder")}
            // A pinned node that no longer exists stays visible so it can be removed.
            unknownLabel={(uuid) => `${uuid} (${t("detail.placement.noNode")})`}
          />
        </DeployField>
        <SystemLabelConditions facets={facets.data?.system_labels} />
        <DeployField name="label_conditions" label={t("detail.placement.edit.labels")} extra={t("detail.placement.edit.labelsHint")} rules={labelRules}>
          <MultiSelect options={labelOptions} placeholder={t("detail.placement.edit.labelsPlaceholder")} allowCreate separators={LABEL_SEPARATORS} clearable />
        </DeployField>
        <DeployField name="placement_strategy" label={t("detail.placement.edit.strategy")}>
          <RadioGroup>
            <label className="inline-flex items-center gap-2"><RadioGroupItem value="spread" />{t("detail.placement.strategy.spread")}</label>
            <label className="inline-flex items-center gap-2"><RadioGroupItem value="binpack" />{t("detail.placement.strategy.binpack")}</label>
          </RadioGroup>
        </DeployField>
      </DeploymentForm>
      <div style={{ width: "100%" }} className="inline-flex flex-col gap-2">
        {!hasInvalid && match.data && (matching === 0
          ? <Alert type="warning" showIcon message={t("detail.placement.edit.noMatch")} />
          : <span className="text-fg-muted">{t("detail.placement.edit.matches", { count: matching, total: match.data.all })}</span>)}
        {error && <Alert type="error" showIcon message={t("detail.placement.edit.failed", { detail: error })} />}
      </div>
          </div>
        </div>
        <DialogFooter>
          <Button variant="tertiary" disabled={saving} onClick={onClose}>{tCommon("actions.cancel")}</Button>
          <Button variant="primary" loading={saving} onClick={() => void save()}>{t("detail.placement.edit.save")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
