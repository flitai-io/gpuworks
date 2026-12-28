import { useCallback, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "../../components/ui/accordion";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Switch } from "../../ui-kit/Switch";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { Tooltip } from "../../components/ui/tooltip";
import { FramedTable } from "../../ui-kit/FramedTable";
import { Notice } from "../../ui-kit/Notice";
import { Pager } from "../../ui-kit/Pager";
import { Spinner } from "../../ui-kit/Spinner";
import { message } from "../../ui-kit/feedback";
import { api } from "../../api";
import { productMessageText } from "../../apiError";
import type { Storage, StorageImportItem, StorageImportResult, StorageScanCandidate, StorageScanSkipped } from "../../storageTypes";
import { storageErrorText } from "../../storageDisplay";
import RegisterStorageModelModal from "./RegisterStorageModelModal";
import { formatBytes } from "../../format";

const pageLimit = 200;
const tablePageSize = 50;
const basisKeys = ["marker", "modelscope", "huggingface", "path"];

function selectable(c: StorageScanCandidate): boolean {
  return !c.imported;
}

/** Candidates that are ticked by default: new and complete. An unfinished download needs a deliberate tick. */
function preselected(c: StorageScanCandidate): boolean {
  return !c.imported && !c.incomplete;
}

export function importItem(c: StorageScanCandidate): StorageImportItem {
  const item: StorageImportItem = { rel_path: c.rel_path, source: c.source, source_id: c.source_id, size_bytes: c.size_bytes };
  if (c.bind_model_id) item.model_id = c.bind_model_id;
  if (c.revision) item.revision = c.revision;
  if (c.subfolder) item.subfolder = c.subfolder;
  return item;
}

/**
 * Scan a shared storage and import what it holds. One node walks the tree page
 * by page; the user ticks directories and importing only writes this control
 * plane's database. Nothing is copied.
 */
export default function StorageScanModal({ storage, onClose, onImported }: {
  storage: Storage | null;
  onClose: () => void;
  onImported: () => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tModels } = useTranslation("models");
  const { t: tCommon } = useTranslation("common");
  const [manual, setManual] = useState(false);
  const [candidates, setCandidates] = useState<StorageScanCandidate[]>([]);
  const [skipped, setSkipped] = useState<StorageScanSkipped[]>([]);
  const [cursor, setCursor] = useState<string | undefined>();
  const [complete, setComplete] = useState(false);
  const [scanning, setScanning] = useState(false);
  const [scanned, setScanned] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [onlyNew, setOnlyNew] = useState(false);
  const [importing, setImporting] = useState(false);
  const [result, setResult] = useState<StorageImportResult | null>(null);
  const [page, setPage] = useState(1);
  const storageId = storage?.id;

  const scan = useCallback(async (from?: string, previous: StorageScanCandidate[] = []) => {
    if (!storageId) return;
    setScanning(true);
    setError(null);
    try {
      const res = await api.scanStorage(storageId, { cursor: from, limit: pageLimit });
      const known = new Set(previous.map((c) => c.rel_path));
      const added = res.candidates.filter(({ rel_path }) => {
        if (known.has(rel_path)) return false;
        known.add(rel_path);
        return true;
      });
      setCandidates((current) => [...current, ...added]);
      setSkipped((current) => [...current, ...res.skipped]);
      setSelected((current) => {
        const next = new Set(current);
        for (const c of added) if (preselected(c)) next.add(c.rel_path);
        return next;
      });
      setCursor(res.next_cursor || undefined);
      setComplete(res.complete);
      setScanned(true);
    } catch (e) {
      setError(storageErrorText(t, e));
    } finally {
      setScanning(false);
    }
  }, [storageId]);

  useEffect(() => {
    setCandidates([]);
    setSkipped([]);
    setCursor(undefined);
    setComplete(false);
    setScanned(false);
    setError(null);
    setSelected(new Set());
    setOnlyNew(false);
    setResult(null);
    setPage(1);
    if (storageId) void scan();
  }, [storageId, scan]);

  const rows = useMemo(() => (onlyNew ? candidates.filter((c) => !c.imported) : candidates), [candidates, onlyNew]);
  const totalPages = Math.max(1, Math.ceil(rows.length / tablePageSize));
  const currentPage = Math.min(page, totalPages);
  const visiblePages = totalPages <= 7 ? totalPages : 5;
  const firstPage = Math.max(1, Math.min(currentPage - 2, totalPages - visiblePages + 1));
  const pageRows = useMemo(() => rows.slice((currentPage - 1) * tablePageSize, currentPage * tablePageSize), [rows, currentPage]);
  const selectableRows = useMemo(() => rows.filter(preselected), [rows]);
  const selectedCount = candidates.filter((c) => selected.has(c.rel_path)).length;
  const allSelected = selectableRows.length > 0 && selectableRows.every((c) => selected.has(c.rel_path));
  const someSelected = !allSelected && selectableRows.some((c) => selected.has(c.rel_path));
  const toggleAll = (checked: boolean) => setSelected((current) => {
    const next = new Set(current);
    for (const c of selectableRows) {
      if (checked) next.add(c.rel_path);
      else next.delete(c.rel_path);
    }
    return next;
  });

  const doImport = async () => {
    if (!storage || importing) return;
    const items = candidates.filter((c) => selected.has(c.rel_path) && selectable(c)).map(importItem);
    if (items.length === 0) return;
    setImporting(true);
    setError(null);
    try {
      const res = await api.importStorage(storage.id, items);
      setResult(res);
      const done = new Set(res.imported.map((i) => i.rel_path));
      setCandidates((current) => current.map((c) => (done.has(c.rel_path) ? { ...c, imported: true } : c)));
      setSelected((current) => new Set([...current].filter((p) => !done.has(p))));
      if (res.imported.length > 0) {
        message.success(t("scan.importedMessage", { count: res.imported.length }));
        onImported();
      }
    } catch (e) {
      setError(storageErrorText(t, e));
    } finally {
      setImporting(false);
    }
  };

  const statusTag = (c: StorageScanCandidate) => {
    if (c.imported) return <Badge size="sm" status="success">{t("scan.status.imported")}</Badge>;
    if (c.incomplete) return <Tooltip content={c.incomplete_reason}><Badge size="sm" status="warning" tabIndex={0}>{t("scan.status.incomplete")}</Badge></Tooltip>;
    return <Badge size="sm" status="info">{t("scan.status.new")}</Badge>;
  };
  const skippedReason = (reason: string) => t(`scan.skipReason.${reason}`, { defaultValue: reason });

  return (
    <Dialog open={!!storage} onOpenChange={(next) => { if (!next && !importing) onClose(); }}>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={importing} style={{ width: "min(980px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader className="shrink-0"><DialogTitle>{t("scan.title", { name: storage?.name ?? "" })}</DialogTitle></DialogHeader>
        {manual && storage && <RegisterStorageModelModal key={storage.id} storageId={storage.id} onClose={() => setManual(false)} onRegistered={onImported} />}
        <div className="-mx-1 flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto px-1 pb-1">
          <span className="text-body text-fg-muted">{t("scan.help")}</span>
          {error && (
            <Notice
              tone="danger"
              title={t("scan.failed")}
              action={!scanned ? <Button variant="secondary" size="sm" onClick={() => void scan()}>{t("scan.retry")}</Button> : undefined}
            >
              {error}
            </Notice>
          )}
          {result && (
            <Notice
              tone={result.failed.length > 0 ? "warning" : "success"}
              title={t("scan.result", { imported: result.imported.length, created: result.imported.filter((i) => i.created).length, failed: result.failed.length })}
            >
              {result.failed.length > 0 && (
                <ul className="m-0 list-disc pl-5">
                  {result.failed.map((f) => <li key={f.rel_path}><code className="font-mono">{f.rel_path}</code> {f.error_detail ? productMessageText(tCommon, f.error_detail) : f.error}</li>)}
                </ul>
              )}
            </Notice>
          )}
          <div className="flex flex-wrap items-center gap-3">
            <label className="inline-flex items-center gap-2 text-body text-fg-default">
              <Checkbox
                checked={allSelected ? true : someSelected ? "indeterminate" : false}
                disabled={selectableRows.length === 0}
                onCheckedChange={(checked) => toggleAll(checked)}
              />
              <span>{t("scan.selectAll", { count: selectableRows.length })}</span>
            </label>
            <Switch className="px-1 py-0" label={t("scan.onlyNew")} checked={onlyNew} onCheckedChange={(checked) => { setOnlyNew(checked); setPage(1); }} />
            <span className="text-label text-fg-muted">{t("scan.found", { count: candidates.length })}</span>
            <Button variant="secondary" size="sm" loading={scanning && !!cursor} disabled={!cursor || scanning} onClick={() => void scan(cursor, candidates)}>{t("scan.continue")}</Button>
            <Button variant="secondary" size="sm" disabled={scanning} onClick={() => { setCandidates([]); setSkipped([]); setSelected(new Set()); setResult(null); setPage(1); void scan(); }}>{t("scan.rescan")}</Button>
            {scanned && complete && !cursor && <span className="text-label text-fg-muted">{t("scan.complete")}</span>}
          </div>
          <FramedTable containerClassName="shrink-0">
            <TableHeader>
              <TableRow>
                <TableHead className="w-10" />
                <TableHead>{t("scan.column.path")}</TableHead>
                <TableHead className="w-24">{t("scan.column.size")}</TableHead>
                <TableHead>{t("scan.column.metadata")}</TableHead>
                <TableHead className="w-36">{t("scan.column.basis")}</TableHead>
                <TableHead className="w-44">{t("scan.column.bind")}</TableHead>
                <TableHead className="w-36">{t("scan.column.status")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {pageRows.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={7} className="py-6 text-center text-fg-muted">
                    {scanning ? <Spinner label={t("scan.scanning")} /> : (scanned ? t("scan.empty") : t("scan.scanning"))}
                  </TableCell>
                </TableRow>
              ) : pageRows.map((c) => (
                <TableRow key={c.rel_path}>
                  <TableCell>
                    <Checkbox
                      checked={selected.has(c.rel_path)}
                      disabled={!selectable(c)}
                      aria-label={t("scan.selectRow", { path: c.rel_path })}
                      onCheckedChange={(checked) => setSelected((current) => {
                        const next = new Set(current);
                        if (checked) next.add(c.rel_path);
                        else next.delete(c.rel_path);
                        return next;
                      })}
                    />
                  </TableCell>
                  <TableCell><code className="font-mono">{c.rel_path}</code></TableCell>
                  <TableCell>{formatBytes(c.size_bytes)}</TableCell>
                  <TableCell>
                    <div className="flex flex-col">
                      <span>{c.format ?? "—"}</span>
                      <span className="text-label text-fg-muted">{c.tasks?.length ? c.tasks.join(", ") : t("scan.unknownTask")}</span>
                      {c.metadata_issues?.length ? (
                        <Tooltip content={c.metadata_issues.map((code) => t(`scan.metadataIssue.${code}`, { defaultValue: code })).join("; ")}>
                          <Badge size="sm" status="warning" tabIndex={0} className="mt-0.5">{t("scan.metadataWarning")}</Badge>
                        </Tooltip>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell>{basisKeys.includes(c.basis) ? t(`scan.basis.${c.basis}`) : c.basis}</TableCell>
                  <TableCell>{c.bind_model_name ? <span>{c.bind_model_name}</span> : <Badge size="sm">{t("scan.newModel")}</Badge>}</TableCell>
                  <TableCell>{statusTag(c)}</TableCell>
                </TableRow>
              ))}
            </TableBody>
          </FramedTable>
          {rows.length > tablePageSize && <div className="flex flex-wrap items-center justify-end gap-3">
            {Array.from({ length: visiblePages }, (_, index) => firstPage + index).map((number) =>
              <Button key={number} size="sm" variant={currentPage === number ? "primary" : "tertiary"} aria-current={currentPage === number ? "page" : undefined}
                onClick={() => setPage(number)}>{number}</Button>)}
            <Pager page={currentPage} pageSize={tablePageSize} total={rows.length} onChange={setPage} />
          </div>}
          {skipped.length > 0 && (
            <Accordion type="single" collapsible>
              <AccordionItem value="skipped">
                <AccordionTrigger className="px-0">{t("scan.skipped", { count: skipped.length })}</AccordionTrigger>
                <AccordionContent>
                  <ul className="m-0 list-disc pl-5">
                    {skipped.map((s) => <li key={`${s.rel_path}:${s.reason}`}><code className="font-mono">{s.rel_path}</code> {skippedReason(s.reason)}</li>)}
                  </ul>
                </AccordionContent>
              </AccordionItem>
            </Accordion>
          )}
        </div>
        <DialogFooter className="shrink-0">
          <Button type="button" variant="secondary" onClick={() => setManual(true)}>{tModels("register.manualDirectory")}</Button>
          <Button type="button" variant="ghost" disabled={importing} onClick={onClose}>{t("scan.close")}</Button>
          <Button type="button" variant="primary" loading={importing} disabled={selectedCount === 0 || importing} onClick={() => void doImport()}>{t("scan.import", { count: selectedCount })}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
