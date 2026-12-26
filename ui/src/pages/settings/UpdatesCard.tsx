import { TableAction } from "@/components/resourceTable/TableAction";
import { message } from "../../ui-kit/feedback";
import { FramedTable } from "../../ui-kit/FramedTable";
import { TableHeader, TableHead, TableBody, TableRow, TableCell } from "../../components/ui/table";
import { VersionDrawer } from "./VersionDrawer";
import { Button } from "../../components/ui/button";
import ReplaceUploadedCatalogDialog from "../../components/ReplaceUploadedCatalogDialog";
import { Switch } from "../../ui-kit/Switch";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import CopyButton from "../../components/CopyButton";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, type ServerVersionChoice, type CatalogUpdate, type OfficialInferenceCatalogResult, type OfficialInferenceCatalogSkipped, type ServerUpgradeStarted, type UpdateStatus } from "../../api";
import { APIError, apiErrorText, productMessageText, type ProductMessage } from "../../apiError";
import { formatTime, formatTimeSec } from "../../i18n/datetime";
import { publishUpdateStatus, serverUpdateState } from "../../components/UpdateNotice";
import { Badge } from "../../components/ui/badge";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import { OptionSelect } from "../../ui-kit/OptionSelect";
import type { ServerBuildInfo } from "../../serverBuildInfo";
import { useConsoleUpgrade } from "./useConsoleUpgrade";
import LeaderSinceRow from "./LeaderSinceRow";
import ServerAgentNotice from "./ServerAgentNotice";
import TemplatesSkippedNotice from "./TemplatesSkippedNotice";
import UsageReportSwitch from "./UsageReportSwitch";
import { consoleExtensions } from "../../extensions";
import SettingsSection from "./SettingsSection";


type Busy = "" | "images" | "imagesUpload" | "templates" | "templatesUpload" | "server" | "serverUpload";

interface Row {
  key: "server" | "images" | "templates";
  name: string;
  current: string;
  latest?: string;
  updateAvailable: boolean;
  /** The channel's catalog would replace one uploaded by hand: applying it asks first. */
  replacesUpload: boolean;
  compatible: boolean;
  checkError?: ProductMessage;
}

function imageCatalogLabel(version: string, date?: string, digits = 8) {
  const projection = /^(schema[1-9]\d*)\.([0-9a-f]{8}|[0-9a-f]{64})$/.exec(version);
  if (!projection) return version.replace(/^(\d{4}-\d{2}-\d{2}\.[0-9a-f]{8})-schema[1-9]\d*$/, "$1");
  return (date || projection[1]) + "." + projection[2].slice(0, digits);
}

function imageCatalogRow(row: Row, catalog: CatalogUpdate): Row {
  const { current, latest } = row;
  // An uploaded catalog can have any name, even one that looks like a projection.
  const currentDate = catalog.current_date || (current === latest ? catalog.latest_date : undefined);
  const currentLabel = (digits?: number) => catalog.uploaded ? current : imageCatalogLabel(current, currentDate, digits);
  if (!latest) return { ...row, current: currentLabel() };
  if (current === latest) {
    const label = currentLabel();
    return { ...row, current: label, latest: label };
  }
  // Distinct IDs can share a date and a short hash. Never show identical
  // labels for different versions, especially in the replacement dialog.
  for (const digits of [8, 12]) {
    const left = currentLabel(digits);
    const right = imageCatalogLabel(latest, catalog.latest_date, digits);
    if (left !== right) return { ...row, current: left, latest: right };
  }
  return row;
}

// What each official item looks like next to the channel: the server release,
// the system image catalog and the inference template catalog (ADR 0040).
function rowsOf(status: UpdateStatus, names: Record<Row["key"], string>): Row[] {
  const catalog = (key: "images" | "templates", value: CatalogUpdate): Row => ({
    key, name: names[key], current: value.current, latest: status.available ? value.latest : undefined,
    updateAvailable: value.update_available, compatible: value.compatible,
    replacesUpload: Boolean(status.available && value.replaces_upload),
    checkError: value.check_error,
  });
  return [
    { key: "server", name: names.server, current: status.server.current, latest: status.available ? status.server.latest : undefined, updateAvailable: status.server.update_available, replacesUpload: false, compatible: true },
    imageCatalogRow(catalog("images", status.image_catalog), status.image_catalog),
    catalog("templates", status.template_catalog),
  ];
}

// The settings card that answers "is this installation up to date" for the
// channel the administrator picks: it applies or uploads the two official
// catalogs, and upgrades the server in place when its service manager can
// restart it (otherwise it shows the command).
export default function UpdatesCard() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [request, setBusy] = useState<Busy>("");
  // switchingTo is the channel just picked, shown at once while it is saved
  // and checked; the table keeps the previous answer under the loading veil.
  const [switchingTo, setSwitchingTo] = useState<string | null>(null);

  // Opening the page reuses the server's last check (at most an hour old);
  // the button and a channel switch ask the distribution channel again.
  const checkGeneration = useRef(0);
  const check = useCallback(async (refresh = false) => {
    const generation = ++checkGeneration.current;
    setLoading(true);
    try {
      const next = await api.updates(refresh);
      if (generation !== checkGeneration.current) return;
      setStatus(next);
      publishUpdateStatus(next);
      setLoadError("");
    } catch (error) {
      if (generation === checkGeneration.current) setLoadError(apiErrorText(tCommon, error));
    } finally {
      if (generation === checkGeneration.current) setLoading(false);
    }
  }, [tCommon]);

  useEffect(() => {
    void check();
  }, [check]);

  const onUpgradeResult = useCallback((version: string, recovered: boolean) => {
    if (recovered) message.success(t("updates.serverUpgraded", { version }));
    void check();
  }, [check, t]);
  const { begin, trackDownload, attempt, summary, dismiss, checkingResult, probeVersion, lastCheck } = useConsoleUpgrade(onUpgradeResult);
  const stage = attempt?.phase;
  const waiting = stage === "download" || stage === "restarting" || stage === "unknown";
  const busy = request || (waiting ? "server" : "");

  const switchChannel = async (channel: string) => {
    checkGeneration.current++;
    setSwitchingTo(channel);
    setLoading(true);
    try {
      await api.setUpdateChannel(channel);
      setStatus(current => current && { ...current, channel, available: false, checked_at: "",
        source: undefined, unavailable_reason: undefined, sources: [] });
    } catch (error) {
      setSwitchingTo(null);
      setLoading(false);
      message.error(apiErrorText(tCommon, error));
      return;
    }
    await check(true);
    setSwitchingTo(null);
  };

  // Turning automatic checks on checks at once, and with it tells the
  // channel the fleet; turning them off leaves what an earlier check found.
  const [savingAutoCheck, setSavingAutoCheck] = useState(false);
  const switchAutoCheck = async (enabled: boolean) => {
    setSavingAutoCheck(true);
    try {
      await api.setUpdateAutoCheck(enabled);
      await check();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setSavingAutoCheck(false);
    }
  };

  const apply = async (kind: Busy, action: () => Promise<string>) => {
    setBusy(kind);
    try {
      message.success(await action());
      await check();
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy("");
    }
  };

  const updateImages = (replaceUploaded = false) => apply("images", async () => {
    const result = await api.syncImages(replaceUploaded);
    const channel = status?.image_catalog;
    const date = channel?.latest === result.catalog_version ? channel.latest_date : undefined;
    return t("updates.imagesApplied", { version: imageCatalogLabel(result.catalog_version, date) });
  });
  const uploadImages = (file: File) => apply("imagesUpload", async () => {
    const result = await api.importImageCatalogFile(file);
    return t("updates.imagesApplied", { version: result.catalog_version });
  });
  // What the last template update left out for a newer server stays on the
  // page: a toast would be gone before it is read.
  const [skippedTemplates, setSkippedTemplates] = useState<OfficialInferenceCatalogSkipped[]>([]);
  const templatesApplied = (result: OfficialInferenceCatalogResult) => {
    setSkippedTemplates(result.skipped ?? []);
    return t("updates.templatesApplied", { version: result.version, count: result.models });
  };
  const updateTemplates = () => apply("templates", async () => templatesApplied(await api.syncInferenceTemplates()));
  const uploadTemplates = (file: File) => apply("templatesUpload", async () => templatesApplied(await api.uploadOfficialInferenceCatalog(file)));

  // A console upgrade answers once the binary is swapped; the server then
  // restarts, and the new version either answers or is rolled back.
  const upgradeServer = async (kind: Busy, start: () => Promise<ServerUpgradeStarted>) => {
    dismiss();
    setBusy(kind);
    try {
      begin(await start());
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
    } finally {
      setBusy("");
    }
  };
  const [picker, setPicker] = useState(false);
  const [choice, setChoice] = useState("");
  const [problem, setProblem] = useState("");
  const [confirmed, setConfirmed] = useState<{ channel: string; release: ServerVersionChoice } | null>(null);
  const [replacing, setReplacing] = useState<Row | null>(null);
  const submitting = useRef(false);
  const openVersions = () => { setProblem(""); setChoice(""); setPicker(true); };
  const returnToPicker = () => { setConfirmed(null); setPicker(true); };
  const startSelected = async () => {
    if (!status || !confirmed || submitting.current) return;
    submitting.current = true;
    const { channel, release } = confirmed;
    const id = Array.from(crypto.getRandomValues(new Uint8Array(16)), b => b.toString(16).padStart(2, "0")).join("");
    setConfirmed(null);
    trackDownload(id, status.server.current, release.version);
    try {
      const started = await api.upgradeServer({ channel, version: release.version, sha256: release.sha256, attempt: id });
      begin(started, id);
    } catch (error) {
      if (error instanceof APIError && (error.status < 500 || ["UPDATE_DOWNLOAD_FAILED", "UPDATE_SOURCES_UNAVAILABLE"].includes(error.code))) {
        dismiss();
        setProblem(apiErrorText(tCommon, error));
        setPicker(true);
      } else {
        message.warning(apiErrorText(tCommon, error));
      }
    } finally {
      submitting.current = false;
    }
  };

  const serverState = status && serverUpdateState(status);

  const versionClass = (row: Row) => row.key === "images" && status?.image_catalog.uploaded
    ? "whitespace-normal [overflow-wrap:anywhere]" : "gw-nowrap";
  const stateOf = (row: Row) => {
    if (!status?.available) return <span className="text-fg-muted">{t("updates.unknown")}</span>;
    if (row.checkError) return <span className="text-fg-danger">{productMessageText(tCommon, row.checkError)}</span>;
    if (!row.latest) return <span className="text-fg-muted">{t("updates.notPublished")}</span>;
    if (row.key === "server" && serverState === "unpublishedBuild") return <Badge size="sm" status="neutral">{t("updates.unpublishedBuild")}</Badge>;
    if (row.key === "server" && serverState === "differentChannelVersion") return <Badge size="sm" status="neutral">{t("updates.differentChannelVersion")}</Badge>;
    if (row.replacesUpload) return <Badge size="sm" status="neutral">{t("updates.uploaded")}</Badge>;
    if (!row.updateAvailable) return <Badge size="sm" status="success">{t("updates.upToDate")}</Badge>;
    if (!row.compatible) return <Badge size="sm" status="danger">{t("updates.needsServer")}</Badge>;
    return <Badge size="sm" status="warning">{t("updates.available")}</Badge>;
  };

  // Without an online channel (the server says so) nothing can be picked,
  // checked or applied from one; the uploads and the archive command remain.
  const hasChannel = status?.has_channel !== false;
  const actionsOf = (row: Row) => {
    const canApply = Boolean(status?.available && row.latest && row.updateAvailable && row.compatible);
    if (row.key === "server") {
      if (!status?.server.self_upgrade) {
        const browseVersions = hasChannel && <TableAction label={t("versionPicker.browse")} onClick={openVersions} />;
        const dir = status?.server.install_dir;
        // An installed server that nothing would start again: the fix is to
        // run it behind its supervisor, which restart does on a host and the
        // container's start command does in a container. Both commands, and
        // whether they apply, are the server's: the page shows them as sent.
        const superviseHost = status?.server.supervise_host_command;
        const superviseContainer = status?.server.supervise_container_command;
        if (superviseHost || superviseContainer) {
          return (
            <div className="flex flex-col gap-0.5">
              {browseVersions}
              <span className="text-fg-muted">{t(`updates.blocker.${status?.server.self_upgrade_blocker}`, { defaultValue: status?.server.self_upgrade_blocker, dir })}</span>
              {superviseHost && <>
                <span className="text-fg-muted">{t("updates.superviseHost")}</span>
                <span className="inline-flex items-center gap-1"><code>{superviseHost}</code>
                  <CopyButton size="small" text={superviseHost} label={tCommon("gpuHealth.copyCommand")} />
                </span>
              </>}
              {superviseContainer && <>
                <span className="text-fg-muted">{t("updates.superviseContainer")}</span>
                <span className="inline-flex items-center gap-1"><code>{superviseContainer}</code>
                  <CopyButton size="small" text={superviseContainer} label={tCommon("gpuHealth.copyCommand")} />
                </span>
              </>}
            </div>
          );
        }
        // The command that upgrades the server on its host, if any, is the
        // server's: the page shows it as sent and builds none of its own.
        const hostCommand = status?.server.upgrade_command;
        // An older install straight in the agent's shared root, which root
        // keeps: it says why before the command.
        if (status?.server.self_upgrade_blocker === "shared_root" && hostCommand) {
          return (
            <div className="flex flex-col items-start gap-0.5">
              {browseVersions}
              <span className="text-fg-muted">{t("updates.sharedRootUpgrade", { dir })} <HelpTip content={t("updates.sharedRootUpgradeHelp")} /></span>
              <span className="inline-flex items-center gap-1"><code className="font-mono">{hostCommand}</code>
                <CopyButton size="small" text={hostCommand} label={tCommon("gpuHealth.copyCommand")} />
              </span>
            </div>
          );
        }
        // A cluster member gets no command from the server: the single-server
        // upgrade refuses there too. A settings tab that upgrades the cluster
        // takes the package there.
        const clusterTab = status?.server.self_upgrade_blocker === "cluster_member" ? clusterUpgradeTab() : undefined;
        if (clusterTab) {
          const tab = t(clusterTab.labelKey);
          return (
            <div className="flex flex-col gap-0.5">
              <span className="text-fg-muted">{t("updates.blocker.cluster_member_tab", { tab })}</span>
              <a href={`#${clusterTab.key}`}>{t("updates.openClusterUpgrade", { tab })}</a>
            </div>
          );
        }
        return (
          <div className="flex flex-col gap-0.5">
            {browseVersions}
            {hostCommand && <span className="inline-flex items-center gap-1"><code>{hostCommand}</code>
              <CopyButton size="small" text={hostCommand} label={tCommon("gpuHealth.copyCommand")} />
            </span>}
            {status?.server.self_upgrade_blocker && <span className="text-fg-muted">{t(`updates.blocker.${status.server.self_upgrade_blocker}`, { defaultValue: status.server.self_upgrade_blocker })}</span>}
          </div>
        );
      }
      return (
        <div className="flex items-center flex-wrap gap-2">
          {hasChannel && <TableAction label={t("versionPicker.title")} hint={serverState === "upToDate" ? t("updates.upToDate") : t("rowBusy")} onClick={openVersions} disabled={serverState === "upToDate" || Boolean(busy) || waiting || loading} />}
          <UploadButton label={t("updates.uploadServer")} accept=".tgz,.gz,application/gzip"
            disabled={busy !== "" || waiting} loading={busy === "serverUpload"}
            onFile={file => upgradeServer("serverUpload", () => api.uploadServerArchive(file))} />
        </div>
      );
    }
    const images = row.key === "images";
    return (
      <div className="flex items-center flex-wrap gap-2">
        {/* The channel's catalog replaces an uploaded one only on request: it would delete the versions only the upload has. */}
        {hasChannel && <TableAction label={t(row.replacesUpload ? "updates.useChannel" : "updates.apply")}
          disabled={!(canApply || row.replacesUpload) || busy !== ""}
          hint={busy ? t("rowBusy") : !status?.available ? t("updates.unknown") : !row.latest ? t("updates.notPublished") : !row.updateAvailable ? t("updates.upToDate") : t("updates.needsServer")}
          loading={busy === (images ? "images" : "templates")}
          onClick={() => row.replacesUpload ? setReplacing(row) : void (images ? updateImages() : updateTemplates())} />}
        <UploadButton label={images ? t("updates.uploadManifest") : t("updates.uploadPackage")}
          accept={images ? ".json,application/json" : ".tgz,.gz,application/gzip"}
          disabled={busy !== ""} loading={busy === (images ? "imagesUpload" : "templatesUpload")}
          onFile={images ? uploadImages : uploadTemplates} />
      </div>
    );
  };


  const names = { server: t("updates.server"), images: t("updates.images"), templates: t("updates.templates") };
  const channelOptions = [
    { value: "release", label: t("updates.channelRelease") },
    { value: "nightly", label: t("updates.channelNightly") },
  ];
  const channel = switchingTo ?? status?.channel ?? "";
  // Nobody has been asked yet: automatic checks are off and no one clicked.
  const notChecked = Boolean(status && !status.available && !status.unavailable_reason && status.sources.length === 0);
  const channelName = (value: string) => channelOptions.find((option) => option.value === value)?.label ?? value;
  const showServerNotice = waiting || stage === "rollback" || stage === "failed" || Boolean(summary);
  const serverNotice = <div className="gw-server-notices">
    {stage === "download" && <Notice title={t("versionPicker.download",{version:attempt?.to})}>{t("versionPicker.downloadHelp")}</Notice>}
    {stage === "restarting" && <Notice title={t("versionPicker.restarting",{version:attempt?.to})}>{t("updates.serverUpgradingHelp")}</Notice>}
    {stage === "unknown" && <Notice tone="warning" title={t("versionPicker.unknown")} action={
      <Button variant="secondary" size="sm" disabled={checkingResult} loading={checkingResult} onClick={probeVersion}>
        {t("versionPicker.recheckRunning")}
      </Button>
    }>
      <div>{t("versionPicker.unknownNote", {version:attempt?.to})}</div>
      {lastCheck && <div>{t(`versionPicker.probe.${lastCheck.reason}`, {time:formatTimeSec(lastCheck.at), version:lastCheck.version})}</div>}
    </Notice>}
    {stage === "rollback" && <Notice tone="warning" title={t("versionPicker.restored", {version:attempt?.from})}
      action={<Button variant="secondary" size="sm" onClick={dismiss}>{t("versionPicker.acknowledge")}</Button>}>
      {t("versionPicker.restoredHelp", {version:attempt?.to})}
    </Notice>}
    {stage === "failed" && <Notice tone="danger" title={t("versionPicker.failed", {version:attempt?.to})}
      action={<Button variant="secondary" size="sm" onClick={dismiss}>{t("versionPicker.acknowledge")}</Button>} />}
    {summary && <ServerAgentNotice summary={summary} dismiss={dismiss} />}
  </div>;
  return (
    // The preferences are secondary to the page: switches at the right end of its title row, not beside the title.
    <SettingsSection id="updates" classNames={{ header: "gw-card-head", body: "gw-card-body" }} title={t("updates.title")} extra={
      <div className="gw-preferences">
        {status && hasChannel && (
          <div className="flex items-center gap-2" role="group">
            <Switch id="update-auto-check" label={t("updates.autoCheck")} checked={status.auto_check}
              className="p-0" aria-busy={savingAutoCheck}
              disabled={savingAutoCheck || !status.channel_editable || busy !== "" || waiting || switchingTo !== null}
              onCheckedChange={value => void switchAutoCheck(value)} />
            <HelpTip content={status.auto_check ? t("updates.autoCheckOnHelp") : t("updates.autoCheckOffHelp")} />
          </div>
        )}
        <UsageReportSwitch />
      </div>
    }>
      <div className="gw-updates">
        {status && <RunningBuild version={status.server.current} build={status.server.current_build} hasChannel={hasChannel} clusterMember={status.server.self_upgrade_blocker === "cluster_member"} />}
        <SettingsSection headingId="update-version-heading" title={t("updates.updateGroup")}>
          <div className="gw-update-body">
            {!status && showServerNotice && serverNotice}
            {loadError && <Notice tone="danger" title={loadError} />}
            {status && notChecked && !loading && !loadError && <Notice tone="info" title={t("updates.notChecked")}>{t("updates.notCheckedHelp")}</Notice>}
            {status && !notChecked && !status.available && !loading && <UnavailableAlert status={status} channelName={channelName(status.channel)} />}
            {hasChannel && <div className="gw-toolbar">
              {status && <div className="gw-channel">
                <span className="gw-channel-label">{t("updates.channel")}</span>
                <OptionSelect aria-label={t("updates.channel")} value={channel} options={channelOptions}
                  disabled={!status.channel_editable || busy !== "" || waiting || switchingTo !== null}
                  onChange={value => void switchChannel(value)} />
                <p className="gw-channel-help">{channel === "release" ? t("updates.channelReleaseNote") : t("updates.channelNightlyNote")}</p>
              </div>}
              <div className="gw-check">
                {status && (loading || !notChecked) && <span>{loading ? t("updates.checking") : t("updates.checkedAt", { time: formatTime(status.checked_at) })}</span>}
                <Button variant="secondary" leadingIcon={ConsoleIcon.refresh} loading={loading} aria-busy={loading} onClick={() => void check(true)}>{t("updates.check")}</Button>
              </div>
            </div>}
            {status && <div className="gw-items-table">
              <div className="relative" aria-busy={loading}>
                <div className={loading ? "pointer-events-none opacity-50" : undefined}>
                  <FramedTable>
                    <TableHeader><TableRow>
                      <TableHead className="gw-nowrap">{t("updates.updateItem")}</TableHead>
                      <TableHead className="gw-nowrap">{t("updates.current")}</TableHead>
                      {hasChannel && <>
                        <TableHead className="gw-nowrap">{t("updates.channelLatest")}</TableHead>
                        <TableHead className="gw-nowrap">{t("updates.state")}</TableHead>
                      </>}
                      <TableHead className="gw-actions-col">{t("updates.actions")}</TableHead>
                    </TableRow></TableHeader>
                    <TableBody>{rowsOf(status, names).map((row) => <Fragment key={row.key}>
                      <TableRow>
                        <TableCell className="gw-nowrap"><span className="gw-item-name">{row.name}</span></TableCell>
                        <TableCell className={versionClass(row)}>
                          <span className="gw-mini-label" aria-hidden="true">{t("updates.current")}</span>{row.current || "—"}
                        </TableCell>
                        {hasChannel && <>
                          <TableCell className={versionClass(row)}>
                            <span className="gw-mini-label" aria-hidden="true">{t("updates.channelLatest")}</span>
                            {row.latest ? <span>{row.latest}</span> : <span className="text-fg-muted">—</span>}
                          </TableCell>
                          <TableCell className="gw-nowrap">{stateOf(row)}</TableCell>
                        </>}
                        <TableCell className="gw-actions-col">{actionsOf(row)}</TableCell>
                      </TableRow>
                      {row.key === "server" && showServerNotice && <TableRow className="gw-notice-row">
                        <TableCell colSpan={hasChannel ? 5 : 3}>{serverNotice}</TableCell>
                      </TableRow>}
                    </Fragment>)}</TableBody>
                  </FramedTable>
                </div>
                {loading && <div aria-hidden="true" className="absolute inset-0" />}
              </div>
            </div>}
            <TemplatesSkippedNotice skipped={skippedTemplates} />
          </div>
        </SettingsSection>
      </div>
      {status && <VersionDrawer open={picker} canInstall={status.server.self_upgrade}
        blocker={status.server.self_upgrade_blocker ? t(`updates.blocker.${status.server.self_upgrade_blocker}`, { defaultValue: status.server.self_upgrade_blocker, dir: status.server.install_dir }) : undefined}
        server={status.server} channel={status.channel} initial={choice} problem={problem} onRefresh={() => setProblem("")}
        onClose={() => setPicker(false)} onChoose={release => { setChoice(release.version); setPicker(false); setConfirmed({channel:status.channel, release}); }} />}
      <Dialog open={Boolean(confirmed)} onOpenChange={open => { if (!open) returnToPicker(); }}>
        <DialogContent nestedBackdrop size="lg" closeButtonLabel={tCommon("actions.close")}>
          <DialogHeader><DialogTitle>{t("versionPicker.confirmTitle",{version:confirmed?.release.version})}</DialogTitle></DialogHeader>
          {confirmed && status?.server.current_build?.build_channel &&
            status.server.current_build.build_channel !== confirmed.channel &&
            <Notice className="mb-4" tone="warning" title={t("versionPicker.crossChannelWarning")} />}
          {confirmed && status?.server.unpublished_build && <Notice className="mb-4" tone="warning" title={t("versionPicker.unpublishedWarning")} />}
          {confirmed?.release.downgrades_schema && <Notice className="mb-4" tone="warning" title={t("versionPicker.schemaWarning")} />}
          <p className="mb-3"><strong>{status?.server.current_build?.build_channel || "—"} · {status?.server.current}</strong> → <strong>{confirmed?.channel} · {confirmed?.release.version}</strong></p>
          <p>{t("updates.serverConfirm")}</p>
          <DialogFooter>
            <Button variant="secondary" onClick={returnToPicker}>{t("versionPicker.back")}</Button>
            <Button onClick={startSelected}>{t("versionPicker.confirm")}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <ReplaceUploadedCatalogDialog versions={replacing} onCancel={() => setReplacing(null)} onConfirm={() => { setReplacing(null); void updateImages(true); }} />
    </SettingsSection>
  );
}

function UploadButton({ label, accept, disabled, loading, onFile }: {
  label: string; accept: string; disabled: boolean; loading: boolean; onFile: (file: File) => Promise<void>;
}) {
  const { t } = useTranslation("settings");
  const input = useRef<HTMLInputElement>(null);
  return <>
    <TableAction icon="upload" label={label} disabled={disabled} hint={disabled ? t("rowBusy") : undefined}
      loading={loading} aria-busy={loading} onClick={() => input.current?.click()} />
    <input ref={input} type="file" hidden accept={accept} aria-label={label} disabled={disabled || loading}
      onChange={event => {
        const file = event.currentTarget.files?.[0];
        event.currentTarget.value = "";
        if (file) void onFile(file);
      }} />
  </>;
}

function RunningBuild({ version, build, hasChannel, clusterMember }: { version: string; build?: ServerBuildInfo; hasChannel: boolean; clusterMember: boolean }) {
  const { t } = useTranslation("common");
  const info = build?.version === version ? build : undefined;
  const kind = info && ["stable", "prerelease", "development"].includes(info.kind) ? info.kind : "unknown";
  const showKind = hasChannel || kind !== "unknown";
  const tone = { stable: "success", prerelease: "warning", development: "info", unknown: "neutral" } as const;
  const { t: settings } = useTranslation("settings");
  return <SettingsSection aria-label={settings("updates.currentBuild")} title={<span className="inline-flex items-center gap-1">{settings("updates.currentBuild")} <HelpTip content={settings("updates.serverHelp")} /></span>}>
    <div className="gw-running-build">
    <div className="gw-build-identity">
      <div className="gw-build-id">
        <strong>{version}</strong>
        {showKind && <Badge size="sm" status={tone[kind]}>{t(`buildInfo.kind.${kind}`)}</Badge>}
      </div>
      {showKind && <p>{t(`buildInfo.description.${kind}`)}</p>}
    </div>
    <div className="gw-build-record">
      <dl className="gw-build-meta">
        {info?.build_channel && <>
          <dt>{settings("updates.buildFields.channel")}</dt>
          <dd>{info.build_channel}</dd>
        </>}
        {info?.built_at && <>
          <dt>{settings("updates.buildFields.builtAt")}</dt>
          <dd>{formatTime(info.built_at)}</dd>
        </>}
        {(hasChannel || info?.published_version) && <>
          <dt>{settings("updates.buildFields.matched")}</dt>
          <dd>{info?.published_version || t("buildInfo.unmatched")}</dd>
        </>}
        {/* Only a cluster member has another member to take over from. */}
        {clusterMember && <LeaderSinceRow />}
      </dl>
      {info?.commit && <details className="gw-build-details">
        <summary>{t("buildInfo.details")}</summary>
        <div>
          <code>{t("buildInfo.commit", { commit: info.commit })}</code>
        </div>
      </details>}
    </div>
    </div>
  </SettingsSection>;
}

// UnavailableAlert says why the channel could not be read, so an empty channel
// is not mistaken for a network problem and a proxy that rewrites answers is
// not mistaken for either. An edition with no online channel is told how it
// updates instead.
function UnavailableAlert({ status, channelName }: { status: UpdateStatus; channelName: string }) {
  const { t } = useTranslation("settings");
  switch (status.unavailable_reason) {
    case "no_channel":
      return <p className="gw-channel-help">{t("updates.noChannelFix")}</p>;
    case "unpublished":
      return <Notice tone="info" title={t("updates.unpublished", { channel: channelName })}>{t("updates.unpublishedHelp")}</Notice>;
    case "invalid":
      return <Notice tone="warning" title={t("updates.invalidIndex")}>{t("updates.invalidIndexHelp")}</Notice>;
    default:
      return <Notice tone="warning" title={t("updates.unavailable")}>{t("updates.unavailableHelp")}</Notice>;
  }
}

/** clusterUpgradeTab is the extension settings tab that upgrades a control-plane cluster, if one is registered. */
function clusterUpgradeTab() {
  return consoleExtensions().flatMap((extension) => extension.settingsTabs ?? []).find((tab) => tab.serves?.includes("cluster-upgrade"));
}
