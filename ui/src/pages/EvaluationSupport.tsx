import Download04Icon from "@hugeicons/core-free-icons/Download04Icon";
import { Fragment, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { BenchmarkPoint, BenchmarkRun } from "../api";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "../components/ui/accordion";
import { Button } from "../components/ui/button";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../components/ui/table";
import { createHugeIcon } from "../lib/huge-icon";
import { Facts } from "../ui-kit/Facts";
import { FramedTable } from "../ui-kit/FramedTable";
import { advancedPercentiles, advancedPointFacts } from "./evaluations/advancedPoint";

const DownloadIcon = createHugeIcon(Download04Icon);

const fmt = (value?: number, digits = 1) => value == null || !Number.isFinite(value) ? "-" : value.toLocaleString(undefined, { maximumFractionDigits: digits });

export function Metric({ title, value, suffix }: { title: ReactNode; value?: number; suffix: string }) {
	return (
		<div className="min-w-0 w-1/2 px-[5px] md:w-1/4">
			<div className="flex h-full min-w-0 flex-col rounded-xl border border-border bg-surface-floating p-3">
				<div className="min-w-0 text-label text-fg-muted">{title}</div>
				<div className="mt-1 flex flex-wrap items-baseline gap-x-1">
					<span className="text-heading font-semibold tabular-nums text-fg-default">{value == null ? "-" : Number(value.toFixed(1)).toLocaleString("en-US")}</span>
					{suffix && <span className="text-body font-medium text-fg-muted">{suffix}</span>}
				</div>
			</div>
		</div>
	);
}

export function fmtMs(value?: number) {
	return value == null ? "-" : `${fmt(value)} ms`;
}

export function AdvancedResult({ run, point, expanded = false }: { run: BenchmarkRun; point?: BenchmarkPoint; expanded?: boolean }) {
	const [open, setOpen] = useState(false);
	const { t } = useTranslation("evaluations");
	const rows = advancedPercentiles(point);
	const isOpen = expanded || open;
	return (
		<div className="rounded-xl border border-border-subtle bg-surface-floating">
			<Accordion type="single" collapsible value={isOpen ? "advanced" : ""} onValueChange={(next: string) => setOpen(next === "advanced")}>
				<AccordionItem value="advanced">
					<AccordionTrigger>{t("support.advanced")}</AccordionTrigger>
					<AccordionContent>
						{isOpen && (
							<div className="flex flex-col gap-3">
								<Facts
									columns={2}
									items={advancedPointFacts(point, t).map(({ key, label, lines }) => ({
										key,
										label,
										value: key === "detail" && point?.detail_path ? (
											<Button asChild variant="secondary" size="sm" leadingIcon={DownloadIcon}>
												<a data-report-exclude href={`/api/v1/benchmarks/${run.id}/points/${point.seq}/detail`}>{lines[0]}</a>
											</Button>
										) : (
											lines.map((line, index) => (
												<Fragment key={index}>
													{index > 0 && <br />}
													<span>{line}</span>
												</Fragment>
											))
										),
									}))}
								/>
								<FramedTable size="sm">
									<TableHeader>
										<TableRow>
											<TableHead>{t("support.percentile")}</TableHead>
											<TableHead>TTFT</TableHead>
											<TableHead>TPOT</TableHead>
											<TableHead>Latency</TableHead>
											<TableHead>{t("evidence.chunkInterval")}</TableHead>
										</TableRow>
									</TableHeader>
									<TableBody>
										{rows.map((row, index) => (
											<TableRow key={row.p} index={index}>
												<TableCell>{row.p}</TableCell>
												<TableCell>{fmtMs(row.ttft)}</TableCell>
												<TableCell>{fmtMs(row.tpot)}</TableCell>
												<TableCell>{fmtMs(row.latency)}</TableCell>
												<TableCell>{fmtMs(row.itl)}</TableCell>
											</TableRow>
										))}
									</TableBody>
								</FramedTable>
							</div>
						)}
					</AccordionContent>
				</AccordionItem>
			</Accordion>
		</div>
	);
}
