import { useRef } from "react";
import { useTranslation } from "react-i18next";
import { TableAction } from "@/components/resourceTable/TableAction";
import { Badge } from "../../components/ui/badge";
import { consoleExtensions } from "../../extensions";
import { formatTime } from "../../i18n/datetime";
import type { ServerBuildInfo } from "../../serverBuildInfo";
import type { UpdateStatus } from "../../api";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";
import LeaderSinceRow from "./LeaderSinceRow";
import SettingsSection from "./SettingsSection";

export function UploadButton({ label, accept, disabled, loading, onFile }: {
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

export function RunningBuild({ version, build, hasChannel, clusterMember }: { version: string; build?: ServerBuildInfo; hasChannel: boolean; clusterMember: boolean }) {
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
export function UnavailableAlert({ status, channelName }: { status: UpdateStatus; channelName: string }) {
  const { t } = useTranslation("settings");
  switch (status.unavailable_reason) {
    case "no_channel":
      return <p className="gw-channel-help">{t("updates.noChannelFix")}</p>;
    case "unpublished":
      return <Notice tone="info" title={t("updates.unpublished", { channel: channelName })}>{t("updates.unpublishedHint")}</Notice>;
    case "invalid":
      return <Notice tone="warning" title={t("updates.invalidIndex")}>{t("updates.invalidIndexHint")}</Notice>;
    default:
      return <Notice tone="warning" title={t("updates.unavailable")}>{t("updates.unavailableHint")}</Notice>;
  }
}

/** clusterUpgradeTab is the extension settings tab that upgrades a control-plane cluster, if one is registered. */
export function clusterUpgradeTab() {
  return consoleExtensions().flatMap((extension) => extension.settingsTabs ?? []).find((tab) => tab.serves?.includes("cluster-upgrade"));
}
