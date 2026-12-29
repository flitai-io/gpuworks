import { HelpTip } from "../../ui-kit/HelpTip";
import { Spinner } from "../../ui-kit/Spinner";
import CopyButton from "../../components/CopyButton";
import { message } from "../../ui-kit/feedback";
import { Notice } from "../../ui-kit/Notice";
import { Facts } from "../../ui-kit/Facts";
import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { Switch } from "../../ui-kit/Switch";
import { Button } from "../../components/ui/button";
import { useCallback, useEffect, useState } from "react";
import { Link } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, type MCPStatus } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { useDefaultAddress } from "../../extensions/featureAccess";
import SettingsSection from "./SettingsSection";


/**
 * MCPCard shows whether the MCP service serves, how an outside agent
 * connects to it with a platform API token, and lets an administrator turn
 * it on or off.
 */
export default function MCPCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [status, setStatus] = useState<MCPStatus>();
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);

  const load = useCallback(() => api.mcpStatus()
    .then((s) => { setStatus(s); setLoadError(""); })
    .catch((e) => setLoadError(apiErrorText(tCommon, e))), [tCommon]);
  useEffect(() => { void load(); }, [load]);

  const toggle = async (enabled: boolean) => {
    setSaving(true);
    try {
      setStatus(await api.putMCPSettings(enabled));
      message.success(enabled ? t("mcp.turnedOn") : t("mcp.turnedOff"));
    } catch (e) {
      message.error(apiErrorText(tCommon, e));
    } finally {
      setSaving(false);
    }
  };

  const pending = saving || (!status && !loadError);
  const consoleOrigin = useDefaultAddress("console");
  const endpoint = `${consoleOrigin}${status?.path ?? "/api/v1/mcp"}`;
  const claudeCode = `claude mcp add --transport http gpuworks ${endpoint} \\
  --header "Authorization: Bearer <gwp_token>"`;
  const generic = JSON.stringify({ mcpServers: { gpuworks: { type: "http", url: endpoint, headers: { Authorization: "Bearer <gwp_token>" } } } }, null, 2);

  return (
    <SettingsSection
      title={t("mcp.title")}
      extra={
        <div className="flex items-center gap-2">
          {pending ? <Spinner label={tCommon("picker.loading")} /> :
            status && <span className="text-fg-muted">{status.enabled ? t("mcp.on") : t("mcp.off")}</span>}
          <Switch
            checked={status?.enabled ?? false}
            aria-busy={pending}
            disabled={!isAdmin || !status || saving}
            onCheckedChange={(checked) => void toggle(checked)}
            labelVisibility="sr-only" label={t("mcp.switch")}
          />
        </div>
      }
    >
      {loadError && (
        <Notice tone="danger" title={loadError}
          action={<Button variant="secondary" size="sm" onClick={() => void load()}>{tCommon("actions.retry")}</Button>}
          className="mb-3"
        />
      )}
      <p className="mb-3 text-fg-muted">{t("mcp.description")} <HelpTip content={t("mcp.descriptionHelp")} /></p>
      {!isAdmin && <p className="text-fg-muted">{t("mcp.adminOnly")}</p>}
      <Facts columns={1} className="mb-3" items={[
          { key: "endpoint", label: t("mcp.endpoint"), value: <><code>{endpoint}</code><CopyButton size="small" text={endpoint} label={tCommon("copy.code")} /></> },
          { key: "auth", label: t("mcp.auth"), value: <>{t("mcp.authText")} <Link to="/apikeys?tab=platform">{t("mcp.createToken")}</Link></> },
          { key: "tools", label: t("mcp.tools"), value: <><div className="flex items-center flex-wrap gap-1">{(status?.tools ?? []).map((name) => <code key={name}>{name}</code>)}</div></> },
        ]} />
      <div className="flex items-center gap-2" style={{ marginBottom: 4 }}>
        <span className="font-semibold">{t("mcp.claudeCode")}</span>
        <CopyButton size="small" text={claudeCode} label={tCommon("copy.code")} />
      </div>
      <pre className="code-block" style={{ marginBottom: 12 }}>{claudeCode}</pre>
      <div className="mb-3 flex items-start gap-2" role="group" aria-label={t("mcp.otherClients")}>
        <Accordion type="single" collapsible className="min-w-0 flex-1">
          <AccordionItem value="other">
            <AccordionTrigger>{t("mcp.otherClients")}</AccordionTrigger>
            <AccordionContent><pre className="code-block">{generic}</pre></AccordionContent>
          </AccordionItem>
        </Accordion>
        <CopyButton size="small" text={generic} label={tCommon("copy.code")} />
      </div>
      <Notice tone="info" title={t("mcp.dataNotice")} />
    </SettingsSection>
  );
}
