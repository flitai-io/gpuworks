import { useTranslation } from "react-i18next";
import { Input } from "../../../components/ui/input";
import { FormField } from "../../../ui-kit/form/FormField";
import { Switch } from "../../../ui-kit/Switch";
import ReachFields, { lines, NETWORK_MODES } from "../../computeContainers/ReachFields";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import { usePolicyForm } from "./usePolicyForm";

/** What containers reach, and who may reach their HTTP ports. */
export default function NetworkCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const form = usePolicyForm({
    mode: policy.network_mode, allow: policy.allow_networks.join("\n"), deny: policy.deny_networks.join("\n"),
    container_network: policy.container_network, public_ports: policy.public_ports,
  });
  return (
    <PolicyCard title={t("computeContainers.network.title")} form={form} onSave={({ mode, allow, deny, ...values }) => save({ ...values, network_mode: mode, allow_networks: lines(allow), deny_networks: lines(deny) })}>
      <ReachFields form={form} modes={NETWORK_MODES} />
      <FormField control={form.control} name="container_network" label={t("computeContainers.network.container")} description={t("computeContainers.network.containerHelp")}>
        {(binding) => <Input {...binding} />}
      </FormField>
      <FormField control={form.control} name="public_ports" label={<span className="sr-only">{t("computeContainers.network.publicPorts")}</span>} description={t("computeContainers.network.publicPortsHelp")}>
        {(binding) => <Switch label={t("computeContainers.network.publicPorts")} checked={binding.value} onCheckedChange={binding.onChange} />}
      </FormField>
    </PolicyCard>
  );
}
