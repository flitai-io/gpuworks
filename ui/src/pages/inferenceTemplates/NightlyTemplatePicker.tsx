import { useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { api, type NightlyTemplateSpec, type NightlyTemplates } from "../../api";
import { APIError } from "../../apiError";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Input } from "../../components/ui/input";
import { Alert, AlertTitle } from "../../components/ui/alert";
import { Pager } from "../../ui-kit/Pager";
import { Spinner } from "../../ui-kit/Spinner";
import { specDisplayName } from "../inferenceTemplateFlat";

const pageSize = 8;

export function NightlyTemplatePicker({ onClose }: { onClose: () => void }) {
  const { t, i18n } = useTranslation("inferenceTemplates");
  const navigate = useNavigate();
  const [catalog, setCatalog] = useState<NightlyTemplates>();
  const [query, setQuery] = useState("");
  const [page, setPage] = useState(1);
  const [reload, setReload] = useState(0);
  const [selectedSpec, setSelectedSpec] = useState<NightlyTemplateSpec>();
  const busy = !!selectedSpec;
  const [error, setError] = useState("");
  const [conflict, setConflict] = useState<NightlyTemplateSpec>();

  useEffect(() => {
    const controller = new AbortController();
    api.nightlyTemplates(controller.signal).then(value => {
      if (!controller.signal.aborted) setCatalog(value);
    }).catch(reason => {
      if (!controller.signal.aborted) setError((reason as Error).message);
    });
    return () => controller.abort();
  }, [reload]);

  function refresh() {
    setCatalog(undefined);
    setError("");
    setConflict(undefined);
    setPage(1);
    setReload(old => old + 1);
  }

  async function importSpec(spec: NightlyTemplateSpec, overwrite = false) {
    if (!catalog || busy) return;
    setSelectedSpec(spec);
    setError("");
    setConflict(undefined);
    try {
      const result = await api.importNightlyTemplate(catalog.package_digest, spec.model_id, spec.spec_name, overwrite);
      const params = new URLSearchParams({ template: String(result.template_id), spec_source: "user", spec: result.spec_name });
      onClose();
      navigate(`/deploy?${params}`);
    } catch (reason) {
      if (reason instanceof APIError && reason.code === "NIGHTLY_TEMPLATE_CONFLICT") setConflict(spec);
      else setError((reason as Error).message);
    } finally {
      setSelectedSpec(undefined);
    }
  }

  const terms = query.toLowerCase().trim().split(/\s+/);
  const specs = (catalog?.items || []).filter(spec => {
    const searchable = [spec.model_id, spec.spec_name, spec.display_name_zh_cn, spec.display_name_en, spec.engine].join(" ").toLowerCase();
    return terms.every(term => searchable.includes(term));
  });
  return <Dialog open onOpenChange={open => { if (!open && !busy) onClose(); }}>
    <DialogContent size="lg">
      <DialogHeader><DialogTitle>{t("nightly.browse")}</DialogTitle></DialogHeader>
      {error && <Alert status="danger"><AlertTitle>{error}</AlertTitle><Button onClick={refresh}>{t("flat.retry")}</Button></Alert>}
      {!catalog && !error && <Spinner label={t("page.loading")} />}
      {catalog && <>
        <div className="text-label text-fg-muted">{t("nightly.publication", { version: catalog.version })}</div>
        <Input aria-label={t("nightly.search")} placeholder={t("nightly.search")} value={query}
          disabled={busy} onChange={event => { setQuery(event.target.value); setPage(1); setConflict(undefined); }} />
        {conflict && <Alert status="warning">
          <AlertTitle>{t("nightly.conflict", { model: conflict.model_id, spec: conflict.spec_name })}</AlertTitle>
          <Button onClick={() => void importSpec(conflict, true)}>{t("nightly.replace")}</Button>
        </Alert>}
        <ul className="max-h-[45vh] overflow-auto">
          {specs.slice((page - 1) * pageSize, page * pageSize).map(spec => <li key={JSON.stringify([spec.model_id, spec.spec_name])}
            className="flex items-center justify-between gap-3 border-b border-border py-2">
            <div className="min-w-0 break-words">
              <strong>{spec.model_id}</strong>
              <div className="text-label">{specDisplayName({ ...spec, name: spec.spec_name }, i18n.language)}</div>
              <code className="text-label text-fg-muted">{spec.spec_name}</code>
            </div>
            {catalog.can_import && <Button size="sm" loading={busy && selectedSpec === spec} disabled={busy} onClick={() => void importSpec(spec)}>{t("nightly.import")}</Button>}
          </li>)}
        </ul>
        {!specs.length && <div>{t("flat.empty")}</div>}
        {specs.length > pageSize && <Pager page={page} pageSize={pageSize} total={specs.length} onChange={setPage} />}
      </>}
      <DialogFooter><Button variant="ghost" disabled={busy} onClick={onClose}>{t("flat.cancel")}</Button></DialogFooter>
    </DialogContent>
  </Dialog>;
}
