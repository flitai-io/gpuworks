import { Typography } from "antd";
import { useMemo } from "react";
import { useTranslation } from "react-i18next";
import { useCatalogBenchmarks, useInfo, useSuites } from "../api/hooks/queries";
import { offlineImage, prepareOfflineCommand } from "../utils/offline";
import { CopyButton } from "./misc";

/**
 * Uncached built-in benchmarks of the built-in suites (or of the suites with the given ids), in
 * suite order: what an air-gapped server still lacks for them.
 */
export function useUncachedSuiteBenchmarks(suiteIds?: string[]): string[] {
  const suites = useSuites();
  const catalog = useCatalogBenchmarks({ include_all: true });
  const key = suiteIds?.join(",");
  return useMemo(() => {
    const wanted = key === undefined ? null : new Set(key.split(","));
    const cached = new Map((catalog.data?.items ?? []).map((b) => [b.ref, b.cached]));
    const out: string[] = [];
    for (const s of suites.data?.items ?? [])
      if (s.builtin && (!wanted || wanted.has(s.id)))
        for (const b of s.benchmarks)
          if (b.ref.startsWith("builtin:") && cached.get(b.ref) === false) {
            const name = b.ref.slice("builtin:".length);
            if (!out.includes(name)) out.push(name);
          }
    return out;
  }, [suites.data, catalog.data, key]);
}

/** A command line with its copy button. */
export function CommandLine({ command, copyLabel }: { command: string; copyLabel: string }) {
  return (
    <div
      style={{
        display: "flex",
        alignItems: "center",
        gap: 4,
        background: "var(--studio-code-bg)",
        padding: "4px 8px",
        borderRadius: 2,
      }}
    >
      <code data-testid="offline-command" style={{ flex: 1, minWidth: 0, wordBreak: "break-all", fontSize: 12 }}>
        {command}
      </code>
      <CopyButton text={command} label={copyLabel} />
    </div>
  );
}

/**
 * How to get built-in datasets onto an air-gapped server: run this image's `prepare-offline` on a
 * machine that reaches ModelScope, then import the pack here (see README.md). Benchmarks whose datasets
 * ship in the image are left out of the command (they are seeded into the cache at start).
 */
export function OfflinePrepare({ benchmarks, compact }: { benchmarks: string[]; compact?: boolean }) {
  const { t } = useTranslation();
  const info = useInfo();
  const bundled = new Set(info.data?.offline.bundled_benchmarks ?? []);
  const names = benchmarks.filter((b) => !bundled.has(b));
  const command = prepareOfflineCommand(offlineImage(info.data), names);
  return (
    <div data-testid="offline-prepare">
      {compact ? null : (
        <Typography.Paragraph type="secondary" style={{ margin: "0 0 6px", fontSize: 12 }}>
          {t("datasets:offlinePrepare.intro")}
        </Typography.Paragraph>
      )}
      <ol style={{ margin: "0 0 6px", paddingInlineStart: 18, fontSize: 12 }}>
        <li>{t("datasets:offlinePrepare.step1")}</li>
      </ol>
      <CommandLine command={command} copyLabel={t("datasets:offlinePrepare.copy")} />
      <ol start={2} style={{ margin: "6px 0 0", paddingInlineStart: 18, fontSize: 12 }}>
        <li>{t("datasets:offlinePrepare.step2")}</li>
      </ol>
      {benchmarks.length > names.length ? (
        <Typography.Paragraph type="secondary" style={{ margin: "6px 0 0", fontSize: 12 }}>
          {t("datasets:offlinePrepare.bundledSkipped", {
            names: benchmarks.filter((b) => bundled.has(b)).join(", "),
          })}
        </Typography.Paragraph>
      ) : null}
    </div>
  );
}
