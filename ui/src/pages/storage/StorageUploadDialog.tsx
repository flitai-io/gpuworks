import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Checkbox } from "../../components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { FileDrop } from "../../ui-kit/FileDrop";
import { Notice } from "../../ui-kit/Notice";
import { Progress } from "../../ui-kit/Progress";
import { message } from "../../ui-kit/feedback";
import { APIError } from "../../apiError";
import { formatBytes } from "../../format";
import { storageErrorText } from "../../storageDisplay";
import {
  archiveFormatOf, archiveStem, joinStorageRel, validEntryName, type StorageUploadResult,
} from "../../storageTypes";
import { isUploadAbort, StorageUploadNetworkError, uploadStorageFile, type StorageUploadProgress } from "../../storageUpload";

type Phase = "idle" | "uploading" | "exists" | "failed";

/**
 * Uploads one file into dir in a single request, with a progress bar and a
 * cancel button; an archive can be unpacked into a new directory instead. A
 * target that exists is reported and can be overwritten. Only explicit
 * cancellation or unmounting the dialog aborts a running upload.
 */
export default function StorageUploadDialog({ storageId, node, dir, onClose, onUploaded }: {
  storageId: number;
  node?: string;
  dir: string;
  onClose: () => void;
  onUploaded: (result: StorageUploadResult) => void;
}) {
  const { t } = useTranslation("storage");
  const { t: tCommon } = useTranslation("common");
  const [file, setFile] = useState<File | null>(null);
  const [name, setName] = useState("");
  const [nameEdited, setNameEdited] = useState(false);
  const [extract, setExtract] = useState(false);
  const [phase, setPhase] = useState<Phase>("idle");
  const [progress, setProgress] = useState<StorageUploadProgress | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [cancelled, setCancelled] = useState(false);
  const controller = useRef<AbortController | null>(null);
  useEffect(() => () => controller.current?.abort(), []);

  const format = file ? archiveFormatOf(file.name) : undefined;
  const unpack = extract && !!format;
  const suggested = file ? (unpack ? archiveStem(file.name) : file.name) : "";
  const targetName = (nameEdited ? name : suggested).trim();
  const nameValid = validEntryName(targetName);
  const target = joinStorageRel(dir, targetName);
  const uploading = phase === "uploading";
  const shownDir = dir ? `/${dir}` : "/";

  const pick = (picked: File | null) => {
    setFile(picked);
    setExtract(false);
    setNameEdited(false);
    setPhase("idle");
    setError(null);
    setCancelled(false);
    setProgress(null);
  };

  const start = async (overwrite: boolean) => {
    if (!file || !nameValid || uploading) return;
    const abort = new AbortController();
    controller.current = abort;
    setPhase("uploading");
    setError(null);
    setCancelled(false);
    setProgress({ loaded: 0, total: file.size });
    try {
      const result = await uploadStorageFile({
        storageId, node, path: target, file, extract: unpack ? format : "", overwrite, signal: abort.signal, onProgress: setProgress,
      });
      controller.current = null;
      message.success(unpack ? t("browse.uploadDialog.doneFiles", { count: result.files, path: result.path }) : t("browse.uploadDialog.done", { path: result.path }));
      onUploaded(result);
    } catch (e) {
      controller.current = null;
      if (isUploadAbort(e)) {
        setPhase("idle");
        setCancelled(true);
        setProgress(null);
      } else if (e instanceof APIError && e.code === "STORAGE_FILE_EXISTS") {
        setPhase("exists");
      } else {
        setPhase("failed");
        setError(e instanceof StorageUploadNetworkError ? t("browse.uploadDialog.networkError") : storageErrorText(t, e));
      }
    }
  };

  const cancel = () => controller.current?.abort();
  const close = () => {
    if (uploading) return;
    onClose();
  };

  const percent = progress && progress.total > 0 ? Math.floor((progress.loaded / progress.total) * 100) : 0;

  return (
    <Dialog open onOpenChange={(next) => { if (!next) close(); }} disablePointerDismissal={uploading}>
      <DialogContent nestedBackdrop closeButtonDisabled={uploading} closeButtonLabel={tCommon("actions.close")} style={{ width: "min(520px, calc(100vw - 32px))" }} className="flex max-w-none flex-col gap-4">
        <DialogHeader><DialogTitle>{t("browse.uploadDialog.title", { path: shownDir })}</DialogTitle></DialogHeader>
        <div className="flex flex-col gap-3">
          <div onDropCapture={(event) => {
            if (!uploading && event.dataTransfer.items?.[0]?.webkitGetAsEntry?.()?.isDirectory) pick(null);
          }}>
            <FileDrop
              title={t("browse.uploadDialog.pick")}
              hint={t("browse.uploadDialog.pickHint")}
              disabled={uploading}
              onFile={pick}
            />
          </div>
          {file && (
            <>
              <strong className="font-semibold text-fg-default [overflow-wrap:anywhere]">{t("browse.uploadDialog.chosen", { name: file.name, size: formatBytes(file.size) })}</strong>
              {format ? (
                <div className="flex flex-col gap-1">
                  <label className="flex items-center gap-2 text-body text-fg-default">
                    <Checkbox checked={extract} disabled={uploading} onCheckedChange={(checked) => { setExtract(checked); if (phase === "exists") setPhase("idle"); }} />
                    <span>{t("browse.uploadDialog.extract", { format })}</span>
                  </label>
                  <span className="text-label text-fg-muted">{t("browse.uploadDialog.extractHint")}</span>
                </div>
              ) : (
                <span className="text-label text-fg-muted">{t("browse.uploadDialog.noExtract")}</span>
              )}
              <div className="flex flex-col gap-1.5">
                <label htmlFor="storage-upload-name" className="text-body font-medium text-fg-default">{t(unpack ? "browse.uploadDialog.unpackInto" : "browse.uploadDialog.saveAs")}</label>
                <Input
                  id="storage-upload-name"
                  value={nameEdited ? name : suggested}
                  disabled={uploading}
                  aria-invalid={!nameValid ? true : undefined}
                  onChange={(e) => { setName(e.target.value); setNameEdited(true); if (phase === "exists") setPhase("idle"); }}
                />
                <span className={nameValid ? "text-label text-fg-muted [overflow-wrap:anywhere]" : "text-label text-fg-danger"} role={nameValid ? undefined : "alert"}>
                  {nameValid ? t("browse.uploadDialog.target", { path: `/${target}` }) : t("browse.nameInvalid")}
                </span>
              </div>
            </>
          )}
          {uploading && progress && (
            <div className="flex flex-col gap-1">
              <div className="flex items-center gap-2 text-label tabular-nums">
                <Progress value={percent} label={t("browse.uploadDialog.progressLabel")} />
                <span>{percent}%</span>
              </div>
              <span className="text-label text-fg-muted">
                {progress.loaded >= progress.total
                  ? t("browse.uploadDialog.processing")
                  : t("browse.uploadDialog.progress", { loaded: formatBytes(progress.loaded), total: formatBytes(progress.total) })}
              </span>
            </div>
          )}
          {cancelled && <Notice tone="info" title={t("browse.uploadDialog.cancelled")} />}
          {phase === "exists" && <Notice tone="warning" title={t("browse.uploadDialog.exists", { path: `/${target}` })}>{t("browse.uploadDialog.overwriteHint")}</Notice>}
          {phase === "failed" && error && <Notice tone="danger" title={t("browse.uploadDialog.failed")}>{error}</Notice>}
        </div>
        <DialogFooter>
          {uploading ? (
            <Button variant="destructive" onClick={cancel}>{t("browse.uploadDialog.cancelUpload")}</Button>
          ) : phase === "exists" ? (
            <>
              <Button variant="ghost" onClick={close}>{t("browse.uploadDialog.close")}</Button>
              <Button variant="destructive" onClick={() => void start(true)}>{t("browse.uploadDialog.overwrite")}</Button>
            </>
          ) : (
            <>
              <Button variant="ghost" onClick={close}>{t("browse.uploadDialog.close")}</Button>
              <Button variant="primary" disabled={!file || !nameValid} onClick={() => void start(false)}>{t("browse.uploadDialog.start")}</Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
