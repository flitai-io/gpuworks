import { useEffect, useRef, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { zodResolver } from "@hookform/resolvers/zod";
import { z } from "zod";

import { api, usePolling, type DGPUQuotaResult } from "../api";
import { apiErrorText } from "../apiError";
import { Button } from "../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { Skeleton } from "../components/ui/skeleton";
import { Facts } from "../ui-kit/Facts";
import { HelpTip } from "../ui-kit/HelpTip";
import { Notice } from "../ui-kit/Notice";
import { NumberInput } from "../ui-kit/NumberInput";
import { message } from "../ui-kit/feedback";
import { FormField } from "../ui-kit/form/FormField";
import { formSubmit } from "../ui-kit/form/submit";

const GIB = 1024 ** 3;
const MIN_QUOTA_GIB = 0.5;

function fmtGiB(bytes: number) { return `${(bytes / GIB).toFixed(1)} GiB`; }

function QuotaForm({
  deploymentName,
  currentBytes,
  saving,
  error,
  onClose,
  onSubmit,
}: {
  deploymentName: string;
  currentBytes: number;
  saving: boolean;
  error: string;
  onClose: () => void;
  onSubmit: (vramLimitGiB: number) => Promise<void>;
}) {
  const { t } = useTranslation("gpus");
  const { t: tCommon } = useTranslation("common");
  const formRef = useRef<HTMLFormElement>(null);
  const schema = z.object({
    vram_limit_gib: z.number().nullable().superRefine((value, ctx) => {
      if (value == null || !Number.isFinite(value)) {
        ctx.addIssue({ code: "custom", message: t("quota.required") });
        return;
      }
      if (value < MIN_QUOTA_GIB) {
        ctx.addIssue({ code: "custom", message: t("quota.min") });
      }
    }),
  });
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    mode: "onChange",
    shouldFocusError: false,
    defaultValues: { vram_limit_gib: currentBytes / GIB },
  });
  const watched = useWatch({ control: form.control, name: "vram_limit_gib" });
  const saveDisabled = watched == null || watched < MIN_QUOTA_GIB || Math.round(watched * GIB) === currentBytes;

  const submit = formSubmit(form, () => formRef.current, async (values) => {
    if (saving || values.vram_limit_gib == null || Math.round(values.vram_limit_gib * GIB) === currentBytes) return;
    await onSubmit(values.vram_limit_gib);
  });

  return (
    <form ref={formRef} noValidate onSubmit={submit}>
      <Facts
        columns={1}
        framed={false}
        items={[
          { key: "deployment", label: t("quota.deployment"), value: deploymentName },
          { key: "current", label: t("quota.current"), value: fmtGiB(currentBytes) },
        ]}
      />
      <div className="mt-4">
        <FormField
          control={form.control}
          name="vram_limit_gib"
          label={t("quota.limit")}
          required
          description={
            <span className="inline-flex items-center gap-1">
              {t("quota.hint")}
              <HelpTip content={t("quota.noteHelp")} />
            </span>
          }
        >
          {(binding) => (
            <NumberInput
              {...binding}
              min={MIN_QUOTA_GIB}
              step={0.5}
              precision={1}
              unit="GiB"
              className="w-[200px]"
              autoFocus
            />
          )}
        </FormField>
      </div>
      {error && <Notice tone="danger" className="mt-4" title={error} />}
      <DialogFooter>
        <Button type="button" variant="ghost" disabled={saving} onClick={onClose}>
          {tCommon("actions.cancel")}
        </Button>
        <Button type="submit" variant="primary" loading={saving} disabled={saveDisabled}>
          {t("quota.save")}
        </Button>
      </DialogFooter>
    </form>
  );
}

// DGPUQuotaModal changes the dGPU memory limit of the deployment a slice
// belongs to. The limit is in effect at once: the server holds each running
// slice to it in place where that is safe and says which slices keep their
// limit until a restart. An engine that sizes its pool at start (vLLM,
// SGLang) uses a new limit only once its instance is restarted, which the
// operator does from the deployment's page; the dialog ends by saying so.
export default function DGPUQuotaModal({ deploymentID, onClose, onChanged }: { deploymentID: number; onClose: () => void; onChanged: () => void }) {
  const { t } = useTranslation("gpus");
  const { t: tCommon } = useTranslation("common");
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<DGPUQuotaResult | null>(null);
  const dep = usePolling(() => api.deployment(deploymentID), 0, [deploymentID]);
  const [loadedID, setLoadedID] = useState<number | null>(null);
  const prevUpdatedAtRef = useRef<Date | null>(null);

  useEffect(() => {
    setError("");
    setResult(null);
    setLoadedID(null);
    prevUpdatedAtRef.current = dep.updatedAt;
  }, [deploymentID]);

  useEffect(() => {
    if (dep.data && dep.updatedAt !== prevUpdatedAtRef.current) {
      setLoadedID(deploymentID);
    }
  }, [dep.data, dep.updatedAt, deploymentID]);

  const activeData = loadedID === deploymentID ? dep.data : null;
  const current = activeData?.vram_limit_bytes ?? 0;

  const save = async (vramLimitGiB: number) => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    setError("");
    try {
      const answer = await api.setDeploymentDGPUQuota(deploymentID, { vram_limit_gib: vramLimitGiB });
      message.success(t("quota.saved"));
      setResult(answer);
      onChanged();
    } catch (err) {
      setError(apiErrorText(tCommon, err));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  const busy = !result && saving;

  return (
    <Dialog
      open
      disablePointerDismissal={busy}
      onOpenChange={(next, details) => {
        if (next) return;
        if (busy || (!result && savingRef.current)) details.cancel();
        else onClose();
      }}
    >
      <DialogContent nestedBackdrop size="lg" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={busy}>
        <DialogHeader>
          <DialogTitle>{t("quota.title")}</DialogTitle>
        </DialogHeader>
        {result ? (
          <>
            <Notice
              tone="success"
              title={
                result.live.length > 0
                  ? t("quota.applied", { limit: fmtGiB(result.deployment.vram_limit_bytes ?? 0), count: result.live.length })
                  : t("quota.appliedDeployment", { limit: fmtGiB(result.deployment.vram_limit_bytes ?? 0) })
              }
            />
            {result.pending.length > 0 && (
              <Notice
                tone="warning"
                className="mt-3"
                title={t("quota.pendingTitle", { count: result.pending.length })}
              >
                <ul className="dgpu-quota-pending">
                  {result.pending.map((item) => (
                    <li key={item.instance_uuid}>
                      <code className="font-mono">{item.instance_uuid.slice(0, 8)}</code>{" "}
                      {t(`quota.pending.${item.reason}`, {
                        used: item.used_bytes != null ? fmtGiB(item.used_bytes) : "",
                        limit: fmtGiB(result.deployment.vram_limit_bytes ?? 0),
                      })}
                    </li>
                  ))}
                </ul>
              </Notice>
            )}
            <p className="mt-3 mb-0 text-body text-fg-muted">{t("quota.restartHint")}</p>
            <DialogFooter>
              <Button asChild variant="secondary">
                <Link to={`/deployments?deployment=${deploymentID}`}>{t("quota.openDeployment")}</Link>
              </Button>
              <Button type="button" variant="primary" onClick={onClose}>
                {t("quota.done")}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <>
            {dep.error && <Notice tone="danger" title={apiErrorText(tCommon, dep.error)} />}
            {!activeData && !dep.error && (
              <div className="space-y-3" aria-busy="true">
                <Skeleton className="h-4 w-2/3" />
                <Skeleton className="h-4 w-1/2" />
                <Skeleton className="h-9 w-[200px]" />
              </div>
            )}
            {activeData ? (
              <QuotaForm
                key={deploymentID}
                deploymentName={activeData.name}
                currentBytes={current}
                saving={saving}
                error={error}
                onClose={() => { if (!savingRef.current) onClose(); }}
                onSubmit={save}
              />
            ) : (
              <DialogFooter>
                <Button type="button" variant="ghost" onClick={onClose}>
                  {tCommon("actions.cancel")}
                </Button>
                <Button type="button" variant="primary" disabled>
                  {t("quota.save")}
                </Button>
              </DialogFooter>
            )}
          </>
        )}
      </DialogContent>
    </Dialog>
  );
}
