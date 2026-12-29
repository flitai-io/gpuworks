import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { Notice } from "../../ui-kit/Notice";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { Input } from "../../components/ui/input";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { useForm } from "react-hook-form";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";
import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type ServerListen } from "../../api";
import { apiErrorText } from "../../apiError";
import { HelpTip } from "../../ui-kit/HelpTip";
import SettingsSection from "./SettingsSection";


interface FormValues {
  console: string;
  agent: string;
  gateway: string;
}

// Addresses are typed as a comma- or space-separated list; most servers have one.
function splitAddresses(raw: string | undefined): string[] {
  return (raw ?? "").split(/[\s,]+/).map((part) => part.trim()).filter(Boolean);
}

function formOf(listen: ServerListen): FormValues {
  return {
    console: listen.console.join(", "),
    agent: listen.agent.join(", "),
    gateway: listen.gateway.join(", "),
  };
}

// The address the health check can reach while the server restarts is the
// page's own origin, so polling it tells when the new process is up.
async function waitForServer(): Promise<void> {
  const deadline = Date.now() + 60_000;
  await new Promise((resolve) => setTimeout(resolve, 1500));
  while (Date.now() < deadline) {
    try {
      const res = await fetch("/healthz", { cache: "no-store" });
      if (res.ok) return;
    } catch {
      // Still restarting.
    }
    await new Promise((resolve) => setTimeout(resolve, 1000));
  }
}

export default function ServerListenCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [listen, setListen] = useState<ServerListen | null>(null);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const form = useForm<FormValues>({
    mode: "onChange",
    defaultValues: { console: "", agent: "", gateway: "" },
    resolver: zodResolver(z.object({
      console: z.string().refine((value) => Boolean(value.trim()), t("listen.consoleRequired")),
      agent: z.string(),
      gateway: z.string(),
    })),
  });

  const load = useCallback(() => {
    return api
      .serverListen()
      .then((value) => {
        setListen(value);
        setLoadError("");
        form.reset(formOf(value));
      })
      .catch((error) => setLoadError(apiErrorText(tCommon, error)));
  }, [form, tCommon]);

  useEffect(() => {
    void load();
  }, [load]);

  const save = form.handleSubmit(async (values) => {
    setSaving(true);
    try {
      const saved = await api.updateServerListen({
        console: splitAddresses(values.console),
        agent: splitAddresses(values.agent),
        gateway: splitAddresses(values.gateway),
      });
      setListen(saved);
      form.reset(formOf(saved));
      message.success(t("listen.saved"));
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setSaving(false);
    }
  });

  const restart = async () => {
    setRestarting(true);
    try {
      await api.restartServer();
      message.info(t("listen.restarting"));
      await waitForServer();
      await load();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setRestarting(false);
    }
  };

  const editable = listen?.editable ?? false;

  return (
    <SettingsSection
      title={t("listen.title")}
      extra={<Button loading={saving} disabled={!editable} onClick={() => void save()}>{t("common.save")}</Button>}
    >
      <div className="flex flex-col w-full gap-3 settings-fields">
        <span className="text-fg-muted">{t("listen.description")} <HelpTip content={t("listen.descriptionHelp")} /></span>
        {loadError && <Notice tone="danger" title={loadError} />}
        {listen && !listen.editable && (
          <Notice tone="info" title={listen.per_member ? t("listen.perMember") : listen.overridden ? t("listen.overridden") : t("listen.noConfig")} />
        )}
        {listen?.restart_pending && (
          <Notice tone="warning" title={t("listen.pending")}
            action={listen.restart_mode === "self" ? (
              <Button variant="destructive" size="sm" loading={restarting} onClick={() => void restart()}>{t("listen.restartNow")}</Button>
            ) : undefined}
          >{listen.restart_mode === "command" ? t("listen.restartCommand", { command: listen.restart_command }) : undefined}</Notice>
        )}
        <div className="flex flex-col gap-3">
          <FormField control={form.control} name="console" required label={t("listen.console")} description={<>{t("listen.consoleHint")} <HelpTip content={t("listen.consoleHelp")} /></>}>
            {(field) => <Input {...field} aria-label={t("listen.console")} disabled={!editable} placeholder="192.0.2.156:8800" />}
          </FormField>
          <Accordion type="single" collapsible>
            <AccordionItem value="advanced">
              <AccordionTrigger>{t("listen.advanced")}</AccordionTrigger>
              <AccordionContent>
                <div className="flex flex-col gap-3 pt-2">
                  <FormField control={form.control} name="agent" label={t("listen.agent")} description={<>{t("listen.agentHint")} <HelpTip content={t("listen.agentHelp")} /></>}>
                    {(field) => <Input {...field} disabled={!editable} placeholder={t("listen.inherit")} />}
                  </FormField>
                  <FormField control={form.control} name="gateway" label={t("listen.gateway")} description={t("listen.gatewayHint")}>
                    {(field) => <Input {...field} disabled={!editable} placeholder={t("listen.inherit")} />}
                  </FormField>
                </div>
              </AccordionContent>
            </AccordionItem>
          </Accordion>
        </div>
        {listen && listen.running.length > 0 && (
          <div>
            <span className="text-fg-muted">{t("listen.running")}</span>
            <ul style={{ margin: "4px 0 0", paddingLeft: 20 }}>
              {listen.running.map((binding) => (
                <li key={binding.addr}>
                  <code>{binding.addr}</code>{" "}
                  {binding.functions.map((fn) => <Badge key={fn}>{t(`listen.function.${fn}`)}</Badge>)}
                </li>
              ))}
            </ul>
          </div>
        )}
      </div>
    </SettingsSection>
  );
}
