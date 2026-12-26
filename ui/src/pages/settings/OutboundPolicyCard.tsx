import { AutoTextarea } from "../../ui-kit/AutoTextarea";
import { Notice } from "../../ui-kit/Notice";
import { Switch } from "../../ui-kit/Switch";
import { Skeleton } from "../../components/ui/skeleton";
import { Button } from "../../components/ui/button";
import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { APIError, apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { outboundPolicyApi, type OutboundPolicy } from "../../outboundPolicyApi";
import SettingsSection from "./SettingsSection";

export const OUTBOUND_POLICY_ANCHOR = "outbound-policy";

export default function OutboundPolicyCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [view, setView] = useState<OutboundPolicy | null>(null);
  const [restrict, setRestrict] = useState(false);
  const [hosts, setHosts] = useState("");
  const [reload, setReload] = useState(0);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [conflict, setConflict] = useState(false);
  const [saved, setSaved] = useState(false);

  const accept = (value: OutboundPolicy) => {
    setView(value);
    setRestrict(value.restrict_private_hosts);
    setHosts(value.allow_private_hosts.join("\n"));
    setConflict(false);
  };
  useEffect(() => {
    if (!isAdmin) return;
    let alive = true;
    setLoading(true);
    setError(null);
    outboundPolicyApi.get().then((value) => { if (alive) accept(value); })
      .catch((failure) => { if (alive) setError(failure); })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
  }, [isAdmin, reload]);

  const dirty = view && (restrict !== view.restrict_private_hosts || hosts !== view.allow_private_hosts.join("\n"));
  const editable = isAdmin && view?.editable && !loading && !saving;
  const save = async () => {
    if (!view || !editable || !dirty || conflict) return;
    setSaving(true);
    setError(null);
    setSaved(false);
    try {
      const next = await outboundPolicyApi.put({
        restrict_private_hosts: restrict,
        allow_private_hosts: hosts.split(/\r?\n/).map((host) => host.trim()).filter(Boolean),
        revision: view.revision,
      });
      accept(next);
      setSaved(true);
    } catch (failure) {
      setError(failure);
      if (failure instanceof APIError && failure.code === "SERVER_OUTBOUND_POLICY_CONFLICT") setConflict(true);
    } finally { setSaving(false); }
  };
  const errorText = error instanceof APIError
    ? apiErrorText((key, options) => tCommon(key, { ...options, defaultValue: t("outboundPolicy.failed") }), error)
    : t("outboundPolicy.failed");

  return (
    <SettingsSection id={OUTBOUND_POLICY_ANCHOR} title={t("outboundPolicy.title")}>
      <div className="flex flex-col gap-3" style={{ width: "100%", maxWidth: 760 }}>
        <span className="text-fg-muted">{t("outboundPolicy.description")}</span>
        <Notice tone="info" title={t("outboundPolicy.permanent")} />
        {!isAdmin ? <Notice tone="info" title={t("outboundPolicy.adminOnly")} /> : <>
          {loading && <><span>{t("outboundPolicy.loading")}</span><Skeleton className="w-full h-16" /></>}
          {error != null && <Notice tone="danger" title={errorText} action={
            <Button disabled={loading || saving} onClick={() => { setSaved(false); setReload((value) => value + 1); }}>
              {t(view ? "outboundPolicy.reload" : "outboundPolicy.retry")}
            </Button>
          } />}
          {view && <>
            {!view.editable && <Notice tone="warning" title={t("outboundPolicy.readOnly")} />}
            <form className="flex flex-col gap-4 items-start" onSubmit={(event) => { event.preventDefault(); void save(); }}>
              <div>
                <Switch label={t("outboundPolicy.restrict")} id="outbound-restrict" checked={restrict} disabled={!editable} onCheckedChange={(value) => { setRestrict(value); setSaved(false); }} />
                <div className="text-label text-fg-muted">{t("outboundPolicy.restrictHelp")}</div>
              </div>
              <div className="w-full">
                <label className="text-body" htmlFor="outbound-hosts">{t("outboundPolicy.hosts")}</label>
                <AutoTextarea id="outbound-hosts" minRows={4} maxRows={12} value={hosts} disabled={!editable}
                  onChange={(event) => { setHosts(event.target.value); setSaved(false); }} />
                <div className="text-label text-fg-muted">{t("outboundPolicy.hostsHelp")}</div>
              </div>
              <p className="text-fg-muted">{t("outboundPolicy.persisted")}</p>
              <Button type="submit" loading={saving} disabled={!editable || !dirty || conflict}>{t("common.save")}</Button>
            </form>
          </>}
          {saved && <Notice tone="success" title={t("outboundPolicy.saved")} />}
        </>}
      </div>
    </SettingsSection>
  );
}
