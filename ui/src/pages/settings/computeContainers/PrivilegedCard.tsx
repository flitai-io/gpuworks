import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { api } from "../../../api";
import { Input } from "../../../components/ui/input";
import NodePicker from "../../../nodes/NodePicker";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import { usePolicyForm } from "./usePolicyForm";

const CHOICES = ["none", "label", "list"] as const;

/** Which nodes a privileged container may have, while the security settings allow any. */
export default function PrivilegedCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm(policy.privileged);
  // Unknown is not blocked: the server refuses what it must.
  const [blocked, setBlocked] = useState(false);
  useEffect(() => { api.securitySettings().then((security) => setBlocked(!security.container_host_access), () => undefined); }, []);
  const open = form.watch("open");
  return (
    <PolicyCard title={t("computeContainers.privileged.title")} description={t("computeContainers.privileged.description")} form={form} locked={blocked} onSave={(privileged) => save({ privileged })}>
      {blocked && (
        <Notice tone="info" title={t("computeContainers.privileged.blocked")}>
          {t("computeContainers.privileged.blockedHelp")} <Link to="/settings#security" className="text-fg-brand underline underline-offset-2">{t("computeContainers.privileged.openSecurity")}</Link>
        </Notice>
      )}
      <FormField control={form.control} name="open" label={t("computeContainers.privileged.open")}>
        {(binding) => <OptionSelect id={binding.id} disabled={blocked} value={binding.value} onChange={binding.onChange} options={CHOICES.map((value) => ({ value, label: t(value === "none" ? "computeContainers.privileged.none" : `computeContainers.nodes.${value}`) }))} />}
      </FormField>
      {open === "label" && (
        <FormField control={form.control} name="label" label={t("computeContainers.nodes.labelField")} description={t("computeContainers.nodes.labelHelp")}>
          {(binding) => <Input {...binding} disabled={blocked} />}
        </FormField>
      )}
      {open === "list" && (
        <FormField control={form.control} name="nodes" label={t("computeContainers.nodes.listField")}>
          {({ ref, value, onChange, ...binding }) => <NodePicker ref={ref} mode="multiple" id={binding.id} disabled={blocked} value={value} onChange={(next) => onChange(next ?? [])} />}
        </FormField>
      )}
    </PolicyCard>
  );
}
