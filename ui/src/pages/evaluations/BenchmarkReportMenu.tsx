import { Button } from "../../components/ui/button";
import { DropdownMenu, DropdownTrigger, DropdownContent, useDropdown } from "../../components/ui/dropdown";
import { MenuItem } from "../../components/ui/menu-item";
import { createHugeIcon } from "../../lib/huge-icon";
import { message } from "../../ui-kit/feedback";
import Download04Icon from "@hugeicons/core-free-icons/Download04Icon";
import { Menu } from "@base-ui/react/menu";
import { useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import type { BenchmarkVisualFormat } from "./benchmarkReportExport";

const DownloadIcon = createHugeIcon(Download04Icon);

export type BenchmarkReportFormat = "markdown" | "csv" | "html";

export function benchmarkReportURL(id: number, format: BenchmarkReportFormat, language?: string) {
	const locale = format === "html" && language ? `&lang=${encodeURIComponent(language)}` : "";
	return `/api/v1/benchmarks/${id}/report?format=${format}${locale}`;
}

export function benchmarkReportDownloads(id: number, language?: string) {
	return (["markdown", "csv", "html"] as const).map((format) => ({ format, href: benchmarkReportURL(id, format, language) }));
}

// MenuItem renders a div. Register the native download link with the same
// dropdown so disabled-row navigation and the focus ring include it.
function ReportDownload({ index, href, label }: { index: number; href: string; label: string }) {
	const { registerItem, activeIndex } = useDropdown();
	const ref = useCallback((element: HTMLAnchorElement | null) => registerItem(index, element), [index, registerItem]);
	return <Menu.LinkItem ref={ref} data-proximity-index={index} href={href} download closeOnClick
		className="relative z-content flex h-control-md shrink-0 cursor-pointer items-center rounded-concentric px-2 text-body outline-none">
		<span className={activeIndex === index ? "text-fg-default" : "text-fg-muted"}>{label}</span>
	</Menu.LinkItem>;
}

export default function BenchmarkReportMenu({ runID, onExportVisual, visualDisabled = false }: { runID: number; onExportVisual?: (format: BenchmarkVisualFormat) => Promise<void>; visualDisabled?: boolean }) {
	const { t, i18n } = useTranslation("evaluations");
	const [exporting, setExporting] = useState(false);
	const exportVisual = async (format: BenchmarkVisualFormat) => {
		if (!onExportVisual || exporting) return;
		setExporting(true);
		try { await onExportVisual(format); }
		catch { message.error(t("agentic.export.visualFailed")); }
		finally { setExporting(false); }
	};
	return <DropdownMenu>
		<DropdownTrigger disabled={exporting} render={<Button variant="secondary" loading={exporting} leadingIcon={DownloadIcon}>{t(exporting ? "agentic.export.exporting" : "agentic.export.button")}</Button>} />
		<DropdownContent align="end">
			{onExportVisual && (["html", "png"] as const).map((format, index) =>
				<MenuItem key={format} index={index} label={t(`agentic.export.${format}`)} disabled={visualDisabled} onSelect={() => void exportVisual(format)} />
			)}
			{benchmarkReportDownloads(runID, i18n.resolvedLanguage || i18n.language)
				.filter(({ format }) => !onExportVisual || format !== "html")
				.map(({ format, href }, index) => <ReportDownload key={format} index={index + (onExportVisual ? 2 : 0)}
					href={href} label={t(`agentic.export.${format}`)} />)}
		</DropdownContent>
	</DropdownMenu>;
}
