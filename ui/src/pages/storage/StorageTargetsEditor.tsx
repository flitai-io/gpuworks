import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Input } from "../../components/ui/input";
import { RadioGroup, RadioItem } from "../../components/ui/radio-group";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { MultiSelect } from "../../ui-kit/MultiSelect";
import type { Node } from "../../api";
import { nodeDisplayName } from "../../nodeDisplay";
import { storageTypeInfo } from "../../storageTypes";
import type { NodeOverride, NodeScope, StorageFormErrors, StorageFormValues } from "./storageForm";

/**
 * Which nodes a storage applies to: all of them (with the nodes that use a
 * directory of their own), the ones carrying a label, or
 * chosen one by one, each with its own path override and, for NFS, the choice
 * to use a mount that is already there. A storage the server holds with several
 * of those at once shows all of them together.
 */
export default function StorageTargetsEditor({ values, nodes, errors, onChange }: {
  values: StorageFormValues;
  nodes: Node[];
  errors: StorageFormErrors;
  onChange: (patch: Partial<StorageFormValues>) => void;
}) {
  const { t } = useTranslation("storage");
  const nodeName = (uuid: string) => {
    const node = nodes.find((item) => item.uuid === uuid);
    return node ? nodeDisplayName(node) : uuid.slice(0, 8);
  };
  const setNode = (uuid: string, patch: Partial<NodeOverride>) =>
    onChange({ nodes: values.nodes.map((n) => (n.node_uuid === uuid ? { ...n, ...patch } : n)) });
  const cache = storageTypeInfo(values.type).cache;
  const pickNodes = (uuids: string[]) => {
    const picked = new Set(uuids);
    const existing = new Map(values.nodes.map((node) => [node.node_uuid, node]));
    // Removing membership keeps configured directories and limits as inactive exceptions.
    const preserved = values.nodes.filter((node) => !picked.has(node.node_uuid) && (
      node.override_only || (cache && (node.path || node.cache_path || node.cache_max_bytes != null || node.existing))
    )).map((node) => ({ ...node, override_only: true }));
    const selected = uuids.map((uuid) => ({
      ...(existing.get(uuid) ?? { node_uuid: uuid, path: "", cache_path: "", existing: false }),
      override_only: cache && values.scope === "all" ? (existing.get(uuid)?.override_only ?? true) : false,
    }));
    onChange({
      nodes: [...preserved, ...selected],
      ...(values.scope === "mixed" && !values.allNodes && !selected.length ? { scope: "labels" as const } : {}),
    });
  };
  const setLabel = (index: number, patch: Partial<{ key: string; value: string }>) =>
    onChange({ labels: values.labels.map((l, i) => (i === index ? { ...l, ...patch } : l)) });
  const overrides = cache ? null : values.nodes.map((node) => (
    <div key={node.node_uuid} className="storage-node-override">
      <strong className="font-semibold text-fg-default">{nodeName(node.node_uuid)}</strong>
      <div className="mt-1 flex flex-wrap items-center gap-2">
        <Input className="w-[260px]" aria-label={t("form.scope.pathOverride", { node: nodeName(node.node_uuid) })} placeholder={t("form.scope.pathOverridePlaceholder")} value={node.path} onChange={(e) => setNode(node.node_uuid, { path: e.target.value })} />
        {storageTypeInfo(values.type).cache && (
          <Input className="w-[260px]" aria-label={t("form.scope.cachePathOverride", { node: nodeName(node.node_uuid) })} placeholder={t("form.scope.cachePathOverridePlaceholder")} value={node.cache_path} onChange={(e) => setNode(node.node_uuid, { cache_path: e.target.value })} />
        )}
        {storageTypeInfo(values.type).nfs && (
          <label className="inline-flex items-center gap-2 text-body text-fg-default">
            <Checkbox checked={node.existing} onCheckedChange={(checked) => setNode(node.node_uuid, { existing: checked })} />
            <span>{t("form.scope.existing", { node: nodeName(node.node_uuid) })}</span>
          </label>
        )}
      </div>
    </div>
  ));
  const nodePicker = (label: string, allowClear: boolean) => (
    <MultiSelect
      clearable={allowClear}
      aria-label={label}
      placeholder={label}
      value={values.nodes.filter((n) => !cache || !n.override_only).map((n) => n.node_uuid)}
      onChange={pickNodes}
      options={nodes.map((node) => ({ value: node.uuid, label: nodeDisplayName(node) }))}
    />
  );
  const labelRows = (
    <div className="flex flex-col gap-2">
      {values.labels.map((label, index) => (
        <div key={index} className="flex items-start gap-2">
          <Input aria-label={t("form.scope.labelKey")} placeholder={t("form.scope.labelKey")} value={label.key} onChange={(e) => setLabel(index, { key: e.target.value })} />
          <Input aria-label={t("form.scope.labelValue")} placeholder={t("form.scope.labelValue")} value={label.value} onChange={(e) => setLabel(index, { value: e.target.value })} />
          <Button type="button" variant="ghost" size="sm" iconOnly aria-label={t("form.scope.removeLabel")} disabled={values.labels.length <= 1} onClick={() => onChange({ labels: values.labels.filter((_, i) => i !== index) })}><ConsoleIcon.delete size={16} aria-hidden /></Button>
        </div>
      ))}
      <div>
        <Button type="button" variant="secondary" size="sm" leadingIcon={ConsoleIcon.add} onClick={() => onChange({ labels: [...values.labels, { key: "", value: "" }] })}>{t("form.scope.addLabel")}</Button>
      </div>
    </div>
  );
  const scopeOptions = [
    { value: "all", label: t("form.scope.all") },
    { value: "labels", label: t("form.scope.labels") },
    { value: "nodes", label: t("form.scope.nodes") },
    // A storage held with several kinds of target keeps them all; this choice only exists while it is one.
    ...(values.scope === "mixed" ? [{ value: "mixed", label: t("form.scope.mixed") }] : []),
  ];
  return (
    <div>
      <RadioGroup
        aria-label={t("form.scope.title")}
        value={values.scope}
        onValueChange={(next) => {
          const scope = next as NodeScope;
          onChange(scope === "labels" && values.nodes.some((node) => !node.override_only)
            ? { scope: "mixed", allNodes: false }
            : { scope });
        }}
        className="flex w-auto flex-row flex-wrap gap-1"
      >
        {scopeOptions.map((option, index) => (
          <RadioItem key={option.value} index={index} value={option.value} label={option.label} />
        ))}
      </RadioGroup>
      {values.scope === "all" && (
        <div className="mt-2 flex w-full flex-col gap-2">
          <span className="text-label text-fg-muted">{t("form.scope.allHelp")}</span>
          {!cache && nodePicker(t("form.scope.overrideNodes"), true)}
          {!cache && overrides}
        </div>
      )}
      {values.scope === "labels" && (
        <div className="mt-2 flex w-full flex-col gap-2">
          <span className="text-label text-fg-muted">{t("form.scope.labelsHelp")}</span>
          {labelRows}
        </div>
      )}
      {values.scope === "nodes" && (
        <div className="mt-2 flex w-full flex-col gap-2">
          {nodePicker(t("form.scope.chooseNodes"), false)}
          {!cache && overrides}
        </div>
      )}
      {values.scope === "mixed" && (
        <div className="mt-2 flex w-full flex-col gap-2">
          <span className="text-label text-fg-muted">{t("form.scope.mixedHelp")}</span>
          <label className="inline-flex items-center gap-2 text-body text-fg-default">
            <Checkbox checked={values.allNodes} onCheckedChange={(checked) => onChange({ allNodes: checked })} />
            <span>{t("form.scope.mixedAll")}</span>
          </label>
          {labelRows}
          {nodePicker(t(values.allNodes ? "form.scope.overrideNodes" : "form.scope.chooseNodes"), true)}
          {!cache && overrides}
        </div>
      )}
      {errors.targets && <span role="alert" className="mt-1 block text-label text-fg-danger">{t(`form.error.${errors.targets}`)}</span>}
      {errors.overrides && <span role="alert" className="mt-1 block text-label text-fg-danger">{t(`form.error.${errors.overrides}`)}</span>}
    </div>
  );
}
