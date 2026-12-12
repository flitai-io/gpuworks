import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";

import { api, type GatewayRoutingPreview, type GatewayRoutingSettings, type RoutingRules } from "../../api";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Container, ContainerBody, ContainerHeader } from "../../components/ui/container";
import { Dialog, DialogContent, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { useIsAdmin } from "../../components/useIsAdmin";
import { message } from "../../ui-kit/feedback";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import RoutingRulesEditor from "../routing/RoutingRulesEditor";
import { PlatformImpact } from "../routing/RoutingPreview";

export const GATEWAY_ROUTING_ANCHOR = "gateway-routing";

/**
 * The platform's gateway routing rules (GET/PUT /api/v1/gateway-routing):
 * the defaults of every multi-replica deployment, what they would do to the
 * caller's deployments now (the server's preview), and the deployments that
 * set their own.
 */
export default function GatewayRoutingCard() {
  const { t } = useTranslation("routing");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [settings, setSettings] = useState<GatewayRoutingSettings | null>(null);
  const [rules, setRules] = useState<RoutingRules | null>(null);
  const [preview, setPreview] = useState<GatewayRoutingPreview | null>(null);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [showOverrides, setShowOverrides] = useState(false);
  const load = useCallback(() => {
    setLoadError("");
    api.gatewayRouting()
      .then((next) => { setSettings(next); setRules(next.rules); })
      .catch((error) => setLoadError(apiErrorText(tCommon, error)));
  }, [tCommon]);
  useEffect(load, [load]);
  useEffect(() => {
    if (!rules) return;
    let alive = true;
    const timer = setTimeout(() => {
      api.previewGatewayRouting(rules)
        .then((res) => { if (alive) setPreview(res); })
        .catch(() => { if (alive) setPreview(null); });
    }, 300);
    return () => { alive = false; clearTimeout(timer); };
  }, [rules]);

  const save = async () => {
    if (!rules) return;
    setSaving(true);
    try {
      const next = await api.putGatewayRouting(rules);
      setSettings(next);
      setRules(next.rules);
      message.success(t("settings.saved"));
    } catch (error) {
      message.error(t("settings.saveFailed", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };

  const overrides = settings?.overrides ?? [];
  return (
    <Container id={GATEWAY_ROUTING_ANCHOR}>
      <ContainerHeader>
        <span className="inline-flex items-center gap-1 font-semibold">
          {t("settings.title")}
          <HelpTip content={t("settings.help")} label={t("settings.title")} />
        </span>
        {isAdmin && <Button variant="primary" size="sm" loading={saving} disabled={!rules} onClick={() => void save()}>{t("settings.save")}</Button>}
      </ContainerHeader>
      <ContainerBody>
        {loadError && <Notice tone="danger" title={loadError} action={<Button size="sm" variant="secondary" onClick={load}>{tCommon("actions.retry")}</Button>} />}
        {settings && rules && (
          <div className="flex flex-col gap-6">
            <RoutingRulesEditor
              value={rules}
              onChange={setRules}
              dictionary={settings.dictionary}
              disabled={!isAdmin || saving}
              slowReplicaPreview={preview ? <PlatformImpact preview={preview} /> : undefined}
            />
            <section className="flex flex-col gap-2" aria-label={t("settings.overridesTitle")}>
              <span className="inline-flex items-center gap-2 text-body">
                {overrides.length > 0 ? t("settings.overrides", { count: overrides.length }) : t("settings.overridesNone")}
                {overrides.length > 0 && <Button size="sm" variant="ghost" onClick={() => setShowOverrides(true)}>{t("settings.showOverrides")}</Button>}
              </span>
            </section>
            <section className="flex flex-wrap items-center gap-2 text-body" aria-label={t("settings.builtinTitle")}>
              <h4 className="m-0 inline-flex items-center gap-1 text-body font-semibold">
                {t("settings.builtinTitle")}
                <HelpTip content={[t("settings.builtinCostHelp"), t("settings.builtinKvHelp"), t("settings.builtinCoolingHelp")].join("\n")} label={t("settings.builtinTitle")} />
              </h4>
              <span className="text-fg-muted">{[t("rules.cost"), t("rules.kv"), t("rules.cooling")].join(" · ")}</span>
            </section>
          </div>
        )}
        <Dialog open={showOverrides} onOpenChange={setShowOverrides}>
          <DialogContent closeButtonLabel={tCommon("actions.close")} size="lg" className="flex flex-col gap-4">
            <DialogHeader><DialogTitle>{t("settings.overridesTitle")}</DialogTitle></DialogHeader>
            <Table aria-label={t("settings.overridesTitle")}>
              <TableHeader>
                <TableRow>
                  <TableHead>{t("columns.deployment")}</TableHead>
                  <TableHead>{t("rules.slowStart")}</TableHead>
                  <TableHead>{t("rules.slowReplica")}</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {overrides.map((row) => {
                  const ss = row.override.slow_start;
                  const sr = row.override.slow_replica;
                  return (
                    <TableRow key={row.deployment_id}>
                      <TableCell><Link to={`/deployments?deployment=${row.deployment_id}&tab=routing`}>{row.name}</Link></TableCell>
                      <TableCell>{!ss ? t("settings.followsPlatform") : ss.enabled ? t("rules.slowStartValue", { window: ss.window_seconds, initial: ss.initial_concurrency }) : t("rules.off")}</TableCell>
                      <TableCell>{!sr ? t("settings.followsPlatform") : sr.enabled ? t("rules.slowReplicaValue", { preset: t(`preset.${sr.preset}`), threshold: sr.threshold, keep: sr.keep_percent }) : t("rules.off")}</TableCell>
                    </TableRow>
                  );
                })}
              </TableBody>
            </Table>
          </DialogContent>
        </Dialog>
      </ContainerBody>
    </Container>
  );
}
