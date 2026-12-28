import CopyButton from "../../components/CopyButton";
import { message } from "../../ui-kit/feedback";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { PasswordInput } from "../../ui-kit/PasswordInput";
import { NumberInput } from "../../ui-kit/NumberInput";
import { Notice } from "../../ui-kit/Notice";
import { Facts } from "../../ui-kit/Facts";
import { Switch } from "../../ui-kit/Switch";
import { Input } from "../../components/ui/input";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { useCallback, useEffect, useState } from "react";
import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import { useIsAdmin } from "../../components/useIsAdmin";
import { OutboundHostAccess, useOutboundHostAccess } from "../../components/OutboundHostAccess";
import { resetTraceLinkCache } from "../monitor/useTraceLink";
import type { TelemetryExport, TelemetryExportTest, TelemetryExportUpdate } from "../../telemetryApi";
import { HelpTip } from "../../ui-kit/HelpTip";
import SettingsSection from "./SettingsSection";


/** TELEMETRY_ANCHOR is the fragment links to this card use (/settings#telemetry). */
export const TELEMETRY_ANCHOR = "telemetry";

// A header row being edited. A stored header shows no value: left empty it
// keeps the stored one (sent as null).
interface HeaderRow {
  key: number;
  name: string;
  value: string;
  stored: boolean;
}

interface Draft {
  enabled: boolean;
  endpoint: string;
  headers: HeaderRow[];
  // Percent, 0..100.
  percent: number;
  traceLink: string;
}

let nextKey = 1;

function draftOf(exp: TelemetryExport): Draft {
  return {
    enabled: exp.enabled,
    endpoint: exp.endpoint,
    headers: exp.headers.map((h) => ({ key: nextKey++, name: h.name, value: "", stored: true })),
    percent: Math.round(exp.sample_ratio * 10000) / 100,
    traceLink: exp.trace_link,
  };
}

function updateOf(d: Draft): TelemetryExportUpdate {
  return {
    enabled: d.enabled,
    endpoint: d.endpoint.trim(),
    headers: d.headers
      .filter((h) => h.name.trim() !== "")
      .map((h) => ({ name: h.name.trim(), value: h.stored && h.value === "" ? null : h.value })),
    sample_ratio: d.percent / 100,
    trace_link: d.traceLink.trim(),
  };
}

function when(ms: number | null): string {
  return ms == null ? "—" : dayjs(ms).format("YYYY-MM-DD HH:mm:ss");
}

/**
 * TelemetryCard configures where the gateway's request traces go (an
 * OpenTelemetry collector over OTLP/HTTP), sends a test span with the draft,
 * and shows what the running export did.
 */
export default function TelemetryCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const isAdmin = useIsAdmin();
  const [current, setCurrent] = useState<TelemetryExport>();
  const [draft, setDraft] = useState<Draft>();
  const outboundAccess = useOutboundHostAccess([draft?.endpoint ?? ""], isAdmin && !!draft);
  const [loadError, setLoadError] = useState("");
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [test, setTest] = useState<TelemetryExportTest | { error: string; ok: false; trace_id: ""; traces_url: "" }>();

  const load = useCallback(
    () =>
      api
        .telemetryExport()
        .then((exp) => {
          setCurrent(exp);
          setDraft(draftOf(exp));
          setLoadError("");
        })
        .catch((error) => setLoadError(apiErrorText(tCommon, error))),
    [tCommon],
  );
  useEffect(() => {
    void load();
  }, [load]);

  const edit = (change: Partial<Draft>) => setDraft((d) => (d ? { ...d, ...change } : d));
  const editHeader = (key: number, change: Partial<HeaderRow>) =>
    setDraft((d) => (d ? { ...d, headers: d.headers.map((h) => (h.key === key ? { ...h, ...change } : h)) } : d));

  const save = async () => {
    if (!draft) return;
    setSaving(true);
    try {
      await outboundAccess.authorize();
      const saved = await api.updateTelemetryExport(updateOf(draft));
      setCurrent(saved);
      setDraft(draftOf(saved));
      resetTraceLinkCache(); // request details read the new trace link
      message.success(t("telemetry.saved"));
    } catch (error) {
      message.error(t("error.save", { detail: apiErrorText(tCommon, error) }));
    } finally {
      setSaving(false);
    }
  };

  const runTest = async () => {
    if (!draft) return;
    setTesting(true);
    setTest(undefined);
    try {
      await outboundAccess.authorize();
      setTest(await api.testTelemetryExport(updateOf(draft)));
    } catch (error) {
      setTest({ ok: false, error: apiErrorText(tCommon, error), trace_id: "", traces_url: "" });
    } finally {
      setTesting(false);
    }
  };

  const status = current?.status;
  const editable = isAdmin && !!draft;
  let state = <Badge>{t("telemetry.state.off")}</Badge>;
  if (status?.setting_error) state = <Badge status="danger">{t("telemetry.state.broken")}</Badge>;
  else if (status?.active && status.last_error && (status.last_export_at ?? 0) < (status.last_error_at ?? 0)) state = <Badge status="warning">{t("telemetry.state.failing")}</Badge>;
  else if (status?.active) state = <Badge status="success">{t("telemetry.state.on")}</Badge>;

  return (
    <div id={TELEMETRY_ANCHOR}>
      <SettingsSection
        title={t("telemetry.title")}
        extra={
          <div className="flex items-center gap-2">
            {current && state}
            <Button loading={saving} disabled={!editable} onClick={() => void save()}>
              {t("common.save")}
            </Button>
          </div>
        }
      >
        <div className="flex flex-col w-full gap-2 settings-fields">
          <span className="text-fg-muted">{t("telemetry.description")} <HelpTip content={t("telemetry.descriptionHelp")} /></span>
          {loadError && (
            <Notice tone="danger" title={loadError} action={<Button variant="secondary" size="sm" onClick={() => void load()}>{tCommon("actions.retry")}</Button>} />
          )}
          {!isAdmin && <Notice tone="info" title={t("telemetry.adminOnly")} />}
          {status?.setting_error && <Notice tone="danger" title={t("telemetry.settingError")}>{status.setting_error}</Notice>}
          {draft && (
            <div className="mt-2 flex flex-col gap-3">
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("telemetry.enabled")}</span>
                <Switch className="w-fit p-0" checked={draft.enabled} disabled={!editable} onCheckedChange={(enabled) => edit({ enabled })} labelVisibility="sr-only" label={t("telemetry.enabled")} />
              </div>
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("telemetry.endpoint")}</span>
                <Input
                  value={draft.endpoint}
                  disabled={!editable}
                  placeholder="http://otel-collector:4318"
                  aria-label={t("telemetry.endpoint")}
                  onChange={(e) => edit({ endpoint: e.target.value })}
                />
                <span className="text-label text-fg-muted">{t("telemetry.endpointHint")}</span>
              </div>
              <OutboundHostAccess access={outboundAccess} />
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("telemetry.headers")}</span>
                <div className="flex w-full max-w-[720px] flex-col gap-1.5">
                  {draft.headers.map((h, i) => (
                    <div className="flex items-center gap-2" key={h.key} style={{ width: "100%" }}>
                      <Input
                        value={h.name}
                        disabled={!editable}
                        placeholder="Authorization"
                        aria-label={t("telemetry.headerName", { n: i + 1 })}
                        style={{ width: "35%" }}
                        onChange={(e) => editHeader(h.key, { name: e.target.value })}
                      />
                      <div onMouseDown={(event) => {
                        if ((event.target as Element).closest("button")) event.preventDefault();
                      }} className={h.stored && !h.value ? "min-w-0 flex-1 [&_button]:hidden" : "min-w-0 flex-1"}>
                        <PasswordInput autoComplete="new-password"
                          disabled={!editable}
                          placeholder={h.stored ? t("telemetry.headerKept") : t("telemetry.headerValue")}
                          aria-label={t("telemetry.headerValueOf", { n: i + 1 })}
                          onChange={(e) => editHeader(h.key, { value: e.target.value })}
                        />
                      </div>
                      <Button
                        variant="secondary" iconOnly
                        disabled={!editable}
                        aria-label={t("telemetry.removeHeader", { n: i + 1 })}
                        onClick={() => edit({ headers: draft.headers.filter((x) => x.key !== h.key) })}
                      ><ConsoleIcon.delete /></Button>
                    </div>
                  ))}
                  <Button
                    size="sm" className="self-start"
                    variant="secondary" leadingIcon={ConsoleIcon.add}
                    disabled={!editable}
                    onClick={() => edit({ headers: [...draft.headers, { key: nextKey++, name: "", value: "", stored: false }] })}
                  >
                    {t("telemetry.addHeader")}
                  </Button>
                </div>
                <span className="text-label text-fg-muted">{t("telemetry.headersHint")}</span>
              </div>
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("telemetry.sampleRatio")}</span>
                <NumberInput
                  min={0}
                  max={100}
                  step={1}
                  value={draft.percent}
                  disabled={!editable}
                  unit="%"
                  aria-label={t("telemetry.sampleRatio")}
                  style={{ width: 140 }}
                  onChange={(v) => edit({ percent: v == null ? 100 : Math.min(100, Math.max(0, v)) })}
                />
                <span className="text-label text-fg-muted">{t("telemetry.sampleRatioHint")} <HelpTip content={t("telemetry.sampleRatioHelp")} /></span>
              </div>
              <div className="flex flex-col gap-1.5">
                <span className="text-body">{t("telemetry.traceLink")}</span>
                <Input
                  value={draft.traceLink}
                  disabled={!editable}
                  placeholder="https://grafana.example.com/explore?left=...{trace_id}..."
                  aria-label={t("telemetry.traceLink")}
                  onChange={(e) => edit({ traceLink: e.target.value })}
                />
                <span className="text-label text-fg-muted">{t("telemetry.traceLinkHint")}</span>
              </div>
              <div className="flex items-center flex-wrap gap-2">
                <Button variant="secondary" loading={testing} disabled={!editable || draft.endpoint.trim() === ""} onClick={() => void runTest()}>
                  {t("telemetry.test")}
                </Button>
                <span className="text-fg-muted" style={{ fontSize: 12 }}>
                  {t("telemetry.testHint")}
                </span>
              </div>
              {test && (
                <Notice className="mt-2" tone={test.ok ? "success" : "danger"} title={test.ok ? t("telemetry.testOK") : t("telemetry.testFailed")}>
                  {
                    test.ok ? (
                      <span>
                        {t("telemetry.testTrace")} <code>{test.trace_id}</code><CopyButton size="small" text={test.trace_id} label={tCommon("copy.named", { name: t("monitoring:requests.drawer.traceId") })} />
                      </span>
                    ) : (
                      test.error
                    )
                  }
                </Notice>
              )}
            </div>
          )}
          {status && (
            <Facts columns={1} className="mt-2" title={t("telemetry.status")} items={[
          { key: "sendingTo", label: t("telemetry.sendingTo"), value: <>{status.active ? <code>{status.traces_url}</code> : t("telemetry.notSending")}</> },
          { key: "counts", label: t("telemetry.counts"), value: <>{t("telemetry.countsText", { exported: status.exported, dropped: status.dropped, failed: status.failed, queued: status.queued })}</> },
          { key: "lastExport", label: t("telemetry.lastExport"), value: <>{when(status.last_export_at)}</> },
          { key: "lastError", label: t("telemetry.lastError"), value: <>{status.last_error ? (
                  <p style={{ margin: 0 }}>
                    <span className="text-fg-muted">{when(status.last_error_at)}</span> {status.last_error}
                  </p>
                ) : (
                  "—"
                )}</> },
        ]} />
          )}
        </div>
      </SettingsSection>
    </div>
  );
}
