import dayjs from "dayjs";
import { useTranslation } from "react-i18next";
import type { StorageProbeResult } from "../../storageTypes";
import { formatBytes } from "../../format";
import { nodeRowName } from "../../nodeDisplay";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { HelpTip } from "../../ui-kit/HelpTip";
import { Notice } from "../../ui-kit/Notice";

/** A node's trial mount result, with the target and result-receipt time retained from that check. */
export default function StorageProbePanel({ result }: { result: StorageProbeResult }) {
  const { t } = useTranslation("storage");
  const yes = t("probe.yes");
  const no = t("probe.no");
  const at = result.checked_at ? dayjs(result.checked_at) : null;
  const detailFacts: Fact[] = [
    ...(result.version ? [{ key: "version", label: t("probe.version"), value: result.version }] : []),
    ...(result.options ? [{ key: "options", label: t("probe.options"), value: result.options }] : []),
    { key: "readable", label: t("probe.readable"), value: result.readable ? yes : no },
    { key: "writable", label: t("probe.writable"), value: result.writable ? yes : no },
    ...(result.total_bytes ? [{ key: "capacity", label: t("probe.capacity"), value: t("probe.capacityValue", { available: formatBytes(result.available_bytes ?? 0), total: formatBytes(result.total_bytes) }) }] : []),
  ];
  return (
    <Notice
      tone={result.ok ? (result.writable ? "success" : "warning") : "danger"}
      title={<span className="inline-flex items-center gap-1">{t(result.ok ? "probe.ok" : "probe.failed", { node: nodeRowName(result) })}<HelpTip content={t("probe.scopeHelp")} /></span>}
    >
      <div className="flex flex-col gap-2">
        <Facts
          framed={false}
          columns={1}
          items={[
            { key: "target", label: t("probe.target"), value: result.target || t("probe.unknown") },
            { key: "receivedAt", label: t("probe.receivedAt"), value: at?.isValid() ? at.format("YYYY-MM-DD HH:mm:ss.SSS") : t("probe.unknown") },
          ]}
        />
        {!result.ok ? (
          <>
            {(result.message || result.reason) && <div>{result.message || result.reason}</div>}
            {result.output && <pre className="m-0 whitespace-pre-wrap rounded-md border border-border-subtle bg-surface-raised p-2 font-mono">{result.output}</pre>}
          </>
        ) : (
          <>
            <Facts framed={false} columns={2} items={detailFacts} />
            {!result.writable && <span className="text-fg-warning">{t("probe.readOnlyNotice")}</span>}
          </>
        )}
      </div>
    </Notice>
  );
}
