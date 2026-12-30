import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import type { ComputeContainerEntry } from "../../../computeContainerApi";
import { Input } from "../../../components/ui/input";
import { AutoTextarea } from "../../../ui-kit/AutoTextarea";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import EntryFields from "./EntryFields";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import { lines } from "../../computeContainers/ReachFields";
import { usePolicyForm } from "./usePolicyForm";

/** How long after a change the server is asked what became of it. */
const SETTLE_MS = 1500;

export type EntryValues = { ssh: boolean; sshListen: string; sshAddress: string; http: boolean; httpListen: string; httpAddress: string; tcp: boolean; tcpListen: string; tcpAddress: string };

const toEntry = (values: EntryValues): ComputeContainerEntry => ({
  ssh_listen: values.ssh ? lines(values.sshListen) : [], ssh_address: values.ssh ? values.sshAddress.trim() : "",
  http_listen: values.http ? values.httpListen.trim() : "", http_address: values.http ? values.httpAddress.trim() : "",
  tcp_listen: values.tcp ? values.tcpListen.trim() : "", tcp_address: values.tcp ? values.tcpAddress.trim() : "",
});

/** The SSH gateway and the addresses of HTTP and TCP ports: switched here, in effect at once, with what became of them. */
export default function EntryCard({ policy, save, refresh }: PolicyProps & { refresh: () => void }) {
  const { t } = useTranslation("settings");
  const { entry, entry_state: state } = policy;
  const form = usePolicyForm<EntryValues>({
    ssh: entry.ssh_listen.length > 0, sshListen: entry.ssh_listen.join("\n") || state.suggested_ssh_listen, sshAddress: entry.ssh_address,
    http: Boolean(entry.http_listen || entry.http_address), httpListen: entry.http_listen || (entry.http_address ? "" : state.suggested_http_listen), httpAddress: entry.http_address,
    tcp: Boolean(entry.tcp_listen), tcpListen: entry.tcp_listen || state.suggested_tcp_listen, tcpAddress: entry.tcp_address,
  });
  const [ssh, http, tcp] = form.watch(["ssh", "http", "tcp"]);
  // The server starts listening after it has answered the change.
  const waiting = [state.ssh, state.http, state.tcp].some((door) => door && !door.listening && door.failures.length === 0);
  useEffect(() => {
    if (!waiting) return;
    const timer = window.setTimeout(refresh, SETTLE_MS);
    return () => window.clearTimeout(timer);
  }, [waiting, refresh, policy]);

  return (
    <PolicyCard title={t("computeContainers.entry.title")} description={t("computeContainers.entry.description")} form={form} locked={state.from_file} onSave={(values) => save({ entry: toEntry(values) })}>
      {state.from_file && <Notice tone="info" title={t("computeContainers.entry.fromFile")} />}
      <EntryFields control={form.control} name="ssh" label={t("computeContainers.entry.ssh")} help={t("computeContainers.entry.sshHelp")} on={ssh} locked={state.from_file} door={state.ssh}>
        <FormField control={form.control} name="sshListen" label={t("computeContainers.entry.listen")} description={t("computeContainers.entry.sshListenHelp")}>
          {(binding) => <AutoTextarea {...binding} minRows={1} maxRows={4} />}
        </FormField>
        <FormField control={form.control} name="sshAddress" label={t("computeContainers.entry.sshAddress")} description={t("computeContainers.entry.sshAddressHelp")}>
          {(binding) => <Input {...binding} />}
        </FormField>
      </EntryFields>
      <EntryFields control={form.control} name="http" label={t("computeContainers.entry.http")} help={t("computeContainers.entry.httpHelp")} on={http} locked={state.from_file} door={state.http}>
        <FormField control={form.control} name="httpListen" label={t("computeContainers.entry.httpListen")} description={t("computeContainers.entry.httpListenHelp")}>
          {(binding) => <Input {...binding} />}
        </FormField>
        <FormField control={form.control} name="httpAddress" label={t("computeContainers.entry.httpAddress")} description={t("computeContainers.entry.httpAddressHelp")}>
          {(binding) => <Input {...binding} />}
        </FormField>
      </EntryFields>
      {state.http_on_console_host && <Notice tone="info" title={t("computeContainers.entry.sameHost")}>{t("computeContainers.entry.sameHostHint")}</Notice>}
      <EntryFields control={form.control} name="tcp" label={t("computeContainers.entry.tcp")} help={t("computeContainers.entry.tcpHelp")} on={tcp} locked={state.from_file} door={state.tcp}>
        <FormField control={form.control} name="tcpListen" label={t("computeContainers.entry.httpListen")} description={t("computeContainers.entry.tcpListenHelp")}>
          {(binding) => <Input {...binding} />}
        </FormField>
        <FormField control={form.control} name="tcpAddress" label={t("computeContainers.entry.sshAddress")} description={t("computeContainers.entry.tcpAddressHelp")}>
          {(binding) => <Input {...binding} />}
        </FormField>
      </EntryFields>
    </PolicyCard>
  );
}
