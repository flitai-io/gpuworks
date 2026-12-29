import { MultiSelect } from "../../ui-kit/MultiSelect";
import { Button } from "../../components/ui/button";
import { Badge } from "../../components/ui/badge";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useDeployFormInstance, useDeployWatch, DeployField, DeployList } from "../../ui-kit/form/DeployForm";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";
import type { EligibleNode, Node, PdRoleName } from "../../api";
import { useNodeLookup } from "../../nodes/useNodeLookup";
import EligibleNodePicker from "./EligibleNodePicker";
import { gpuSelectOptions } from "./gpuOptions";

// PdNodeChoice is evaluate's per-node eligibility for the draft a PD row
// belongs to. A caller with no evaluate result at all (the deployment
// detail's PD scale modal, which never evaluates) leaves it undefined and
// every online node is offered enabled.
export type PdNodeChoice = { eligibleNodes?: EligibleNode[] };

// PdNodePicker is a row's node control: online nodes searched on the server.
function PdNodePicker({ choice, ariaLabel, value, onChange, placeholder, allowClear }: { choice: PdNodeChoice; ariaLabel: string; value?: string; onChange?: (value: unknown) => void; placeholder?: string; allowClear?: boolean }) {
  const { t } = useTranslation("deploy");
  return (
    <EligibleNodePicker
      value={value}
      onChange={onChange}
      eligibleNodes={choice.eligibleNodes}
      placeholder={placeholder ?? t("pd.selectNode")}
      allowClear={allowClear}
      aria-label={ariaLabel}
      style={{ width: "100%" }}
    />
  );
}

function gpuOptions(node: Node | undefined, tc: TFunction) {
  return gpuSelectOptions(node?.gpus, tc);
}

// PdFollowerRow is one headless rank of a multi-node unit: another node
// (plus optional GPUs) alongside the unit's own node, in rank order. It has
// no TP/PP of its own - the unit's role states those. followerRootName is
// the follower DeployList's own absolute path ([...unitRootName, fieldName,
// "followers"]), the same "absolute path for useDeployWatch, relative name
// for DeployField" split PdUnitRow itself uses.
function PdFollowerRow({
  role,
  unitIndex,
  followerIndex,
  followerRootName,
  followerFieldName,
  choice,
  onRemove,
}: {
  role: PdRoleName;
  unitIndex: number;
  followerIndex: number;
  followerRootName: (string | number)[];
  followerFieldName: number;
  choice: PdNodeChoice;
  onRemove: () => void;
}) {
  const { t } = useTranslation("deploy");
  const { t: tc } = useTranslation("common");
  const form = useDeployFormInstance();
  const roleLabel = t(`pd.role.${role}`);
  const nodeUUID = useDeployWatch(
    [...followerRootName, followerFieldName, "node_uuid"],
    { form, preserve: true },
  ) as string | undefined;
  const node = useNodeLookup([nodeUUID]).get(nodeUUID ?? "");
  const ariaArgs = { role: roleLabel, index: unitIndex + 1, follower: followerIndex + 1 };
  return (
    <div className="flex items-center gap-2 deploy-pd-follower-row">
      <div style={{ flex: "0 0 auto",  paddingLeft: 24  }}>
        <span className="text-fg-muted">+</span>
      </div>
      <div style={{ flex: "1 1 200px" }}>
        <DeployField
          name={[...followerRootName, followerFieldName, "node_uuid"]}
          noStyle
          rules={[{ required: true, whitespace: true, message: t("pd.unitNodeRequired") }]}
        >
          <PdNodePicker choice={choice} ariaLabel={t("pd.followerNodeAria", ariaArgs)} />
        </DeployField>
      </div>
      <div style={{ flex: "1 1 200px" }}>
        <DeployField
          name={[...followerRootName, followerFieldName, "gpus"]}
          noStyle
          getValueProps={value => ({ value: Array.isArray(value) ? value.map(String) : [] })}
          normalize={value => (value as string[]).map(Number)}
        >
          <MultiSelect
            placeholder={t("pd.autoGpus")}
            aria-label={t("pd.followerGpuAria", ariaArgs)}
            options={gpuOptions(node, tc).map(option => ({ ...option, value: String(option.value) }))}
            clearable
          />
        </DeployField>
      </div>
      <div style={{ flex: "0 0 auto" }}>
        <Button aria-label={t("pd.removeFollower", ariaArgs)} onClick={onRemove} variant="tertiary" iconOnly><ConsoleIcon.delete /></Button>
      </div>
    </div>
  );
}

// PdAutoUnitRow is one role's instance row in a deployment the platform
// places: no node and no GPU pickers - the platform picks both when the unit
// starts, and the preview beside the roles shows where it would go now. The
// row only counts the instance, so it can be removed.
export function PdAutoUnitRow({
  role,
  index,
  onRemove,
  removable,
}: {
  role: PdRoleName;
  index: number;
  onRemove: () => void;
  removable: boolean;
}) {
  const { t } = useTranslation("deploy");
  const roleLabel = t(`pd.role.${role}`);
  return (
    <div className="flex items-center gap-2 deploy-pd-unit-row">
      <div style={{ flex: "1 1 auto" }}>
        <span>{t("pd.autoUnit", { role: roleLabel, index: index + 1 })}</span>{" "}
        <Badge size="sm">{t("pd.autoScheduled")}</Badge>
      </div>
      <div style={{ flex: "0 0 auto" }}>
        <Button
          aria-label={t("pd.removeUnit", { role: roleLabel, index: index + 1 })}
          onClick={onRemove}
          disabled={!removable}
          variant="tertiary"
          iconOnly
        ><ConsoleIcon.delete /></Button>
      </div>
    </div>
  );
}

// PdUnitRow is one role's instance row: node picker, GPU picker, remove
// button, and - once it has at least one follower - the headless ranks
// alongside it (a multi-node unit) with an "add node" action and a hint that
// the role's TP must be set. Shared by the deploy form's PD section
// (DeployPdSection.tsx, rootName ["pd_roles", role, "units"]) and the
// deployment detail's PD scale modal (DeploymentPdScaleModal.tsx, rootName
// ["roles", role, "units"]) - rootName is the enclosing DeployList's own
// absolute field path, needed here only to watch the row's picked node (to
// look up its GPUs), since DeployField names below are already scoped
// relative to that DeployList.
export default function PdUnitRow({
  role,
  index,
  rootName,
  fieldName,
  choice,
  onRemove,
  removable,
  placed,
  isNew = false,
}: {
  role: PdRoleName;
  index: number;
  rootName: (string | number)[];
  fieldName: number;
  choice: PdNodeChoice;
  onRemove: () => void;
  removable: boolean;
  // The platform places the deployment ("auto"): a unit's node is optional
  // (a stated one is the unit's first placement, an unstated one is picked
  // for it), and no card is pinned. A manual deployment names a node per unit.
  placed?: "auto" | "manual";
  // A unit added in this dialog; only these say whether the node is named.
  isNew?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const { t: tc } = useTranslation("common");
  const form = useDeployFormInstance();
  const roleLabel = t(`pd.role.${role}`);
  const nodeUUID = useDeployWatch(
    [...rootName, fieldName, "node_uuid"],
    { form, preserve: true },
  ) as string | undefined;
  const node = useNodeLookup([nodeUUID]).get(nodeUUID ?? "");
  const followersRootName = [...rootName, fieldName, "followers"];
  const auto = placed === "auto";
  // A new unit of an automatic deployment: named or left to the platform.
  const autoNew = auto && isNew;
  return (
    <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
      <div className="flex items-center gap-2 deploy-pd-unit-row">
        <div style={{ flex: "1 1 200px" }}>
          <DeployField
            name={[...rootName, fieldName, "node_uuid"]}
            noStyle
            rules={auto ? undefined : [{ required: true, message: t("pd.unitNodeRequired") }]}
          >
            <PdNodePicker
              choice={choice}
              ariaLabel={t("pd.unitNodeAria", { role: roleLabel, index: index + 1 })}
              placeholder={autoNew ? t("pd.preferNodePlaceholder") : undefined}
              allowClear={autoNew}
            />
          </DeployField>
        </div>
        {autoNew && (
          <div style={{ flex: "0 0 auto" }}>
            <Badge color={nodeUUID ? "blue" : "gray"} size="sm">
              {nodeUUID ? t("pd.nodeNamed") : t("pd.autoScheduled")}
            </Badge>
          </div>
        )}
        {!auto && (
          <div style={{ flex: "1 1 200px" }}>
            <DeployField
              name={[...rootName, fieldName, "gpus"]}
              noStyle
              getValueProps={value => ({ value: Array.isArray(value) ? value.map(String) : [] })}
              normalize={value => (value as string[]).map(Number)}
            >
              <MultiSelect
                placeholder={t("pd.autoGpus")}
                aria-label={t("pd.unitGpuAria", { role: roleLabel, index: index + 1 })}
                options={gpuOptions(node, tc).map(option => ({ ...option, value: String(option.value) }))}
                clearable
              />
            </DeployField>
          </div>
        )}
        <div style={{ flex: "0 0 auto" }}>
          <Button
            aria-label={t("pd.removeUnit", { role: roleLabel, index: index + 1 })}
            onClick={onRemove}
            disabled={!removable}
            variant="tertiary"
            iconOnly
          ><ConsoleIcon.delete /></Button>
        </div>
      </div>
      {!autoNew && (
      <DeployList name={[...rootName, fieldName, "followers"]}>
        {(followerFields, { add: addFollower, remove: removeFollower }) => (
          <div style={{ width: "100%" }} className="inline-flex flex-col gap-[4px]">
            {followerFields.length > 0 && (
              <span style={{ paddingLeft: 24 }} className="text-fg-warning">
                {t("pd.multiNodeTpHint", { role: roleLabel })}
              </span>
            )}
            {followerFields.map((followerField, followerIndex) => (
              <PdFollowerRow
                key={followerField.key}
                role={role}
                unitIndex={index}
                followerIndex={followerIndex}
                followerRootName={followersRootName}
                followerFieldName={followerField.name}
                choice={choice}
                onRemove={() => removeFollower(followerField.name)}
              />
            ))}
            <Button size="sm" style={{ marginLeft: 24 }} onClick={() => addFollower({})} variant="tertiary" dashed leadingIcon={ConsoleIcon.add}>
              {t("pd.addNode", { role: roleLabel, index: index + 1 })}
            </Button>
          </div>
        )}
      </DeployList>
      )}
    </div>
  );
}
