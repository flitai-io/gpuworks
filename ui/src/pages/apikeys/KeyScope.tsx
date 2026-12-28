import { useEffect, useRef, useState } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { z } from "zod";
import { api, type ApiKey, type ApiKeyScope, type Deployment } from "../../api";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Field } from "../../components/ui/field";
import { RadioGroup, RadioGroupItem } from "../../components/ui/radio-group";
import { Tooltip } from "../../components/ui/tooltip";
import { message } from "../../ui-kit/feedback";
import { FormField } from "../../ui-kit/form/FormField";
import { formSubmit } from "../../ui-kit/form/submit";
import { MultiSelect } from "../../ui-kit/MultiSelect";

// The deployments a key may be limited to, loaded once per picker. A failed
// load keeps "all model services" usable and says why the list is empty.
function useDeploymentOptions() {
  const [deployments, setDeployments] = useState<Deployment[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    api
      .deployments()
      .then((list) => live && setDeployments(list.items))
      .catch((e: Error) => live && setError(e.message))
      .finally(() => live && setLoading(false));
    return () => {
      live = false;
    };
  }, []);
  return { deployments, loading, error };
}

export const ALL_DEPLOYMENTS: ApiKeyScope = { all_deployments: true, deployment_ids: [] };

/** KeyScopeInput is a form control choosing all model services or some. */
export function KeyScopeInput({ value = ALL_DEPLOYMENTS, onChange, invalid, describedBy }: {
  value?: ApiKeyScope; onChange?: (next: ApiKeyScope) => void; invalid?: boolean; describedBy?: string;
}) {
  const { t } = useTranslation("apikeys");
  const { deployments, loading, error } = useDeploymentOptions();
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <RadioGroup
        aria-label={t("scope.label")}
        value={value.all_deployments ? "all" : "some"}
        onValueChange={(next) => onChange?.({ all_deployments: next === "all", deployment_ids: value.deployment_ids })}
        className="flex flex-wrap gap-x-6 gap-y-2"
      >
        {(["all", "some"] as const).map((scope) => (
          <label key={scope} className="inline-flex cursor-pointer items-center gap-2 text-body text-fg-default">
            <RadioGroupItem value={scope} aria-label={t(`scope.${scope}`)} />
            {t(`scope.${scope}`)}
          </label>
        ))}
      </RadioGroup>
      {!value.all_deployments && (
        // A field of its own: inside the scope's, the picker would take the scope's label for its name.
        <Field>
          <MultiSelect
            aria-label={t("scope.pick")}
            aria-invalid={invalid}
            aria-describedby={describedBy}
            placeholder={!loading && !error && deployments.length === 0 ? t("scope.noDeployments") : t("scope.pick")}
            loading={loading}
            value={value.deployment_ids.map(String)}
            onChange={(ids) => onChange?.({ all_deployments: false, deployment_ids: ids.map(Number) })}
            options={deployments.map((d) => ({ value: String(d.id), label: d.served_name && d.served_name !== d.name ? `${d.name} (${d.served_name})` : d.name }))}
          />
          {error && <span role="alert" className="text-body text-fg-danger">{t("scope.loadFailed", { detail: error })}</span>}
        </Field>
      )}
    </div>
  );
}

/**
 * scopeRequest is the scope as the server takes it. The picker keeps the
 * chosen services while "all" is selected, so switching back restores them;
 * they are not sent with "all", which the server refuses as contradictory.
 */
export function scopeRequest(v: ApiKeyScope = ALL_DEPLOYMENTS): ApiKeyScope {
  return v.all_deployments ? ALL_DEPLOYMENTS : v;
}

/** scopeSchema asks for at least one service when the key is limited. */
export function scopeSchema(t: (key: string) => string) {
  return z.object({ all_deployments: z.boolean(), deployment_ids: z.array(z.number()) })
    .refine((v) => v.all_deployments || v.deployment_ids.length > 0, t("scope.required"));
}

/** KeyScopeCell shows what a key may call in the key list. */
export function KeyScopeCell({ apiKey }: { apiKey: ApiKey }) {
  const { t } = useTranslation("apikeys");
  if (apiKey.all_deployments) return <Badge size="sm">{t("scope.all")}</Badge>;
  if (!apiKey.deployments.length) {
    return (
      <Tooltip content={t("scope.noneLeftHelp")}>
        <Badge size="sm" status="danger" tabIndex={0}>{t("scope.noneLeft")}</Badge>
      </Tooltip>
    );
  }
  const shown = apiKey.deployments.slice(0, 2);
  const rest = apiKey.deployments.slice(2);
  return (
    <span className="inline-flex flex-wrap gap-1">
      {shown.map((d) => (
        <Badge size="sm" key={d.id} color="blue">{d.served_name || d.name}</Badge>
      ))}
      {rest.length > 0 && (
        <Tooltip content={rest.map((d) => d.served_name || d.name).join(", ")}>
          <Badge size="sm" tabIndex={0}>{t("scope.more", { count: rest.length })}</Badge>
        </Tooltip>
      )}
    </span>
  );
}

const scopeOf = (apiKey: ApiKey): ApiKeyScope => ({ all_deployments: apiKey.all_deployments, deployment_ids: apiKey.deployments.map((d) => d.id) });

/** KeyScopeModal edits a live key's scope; it applies on the key's next request. */
export function KeyScopeModal({ apiKey, onClose, onSaved }: { apiKey: ApiKey | null; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation("apikeys");
  const root = useRef<HTMLFormElement>(null);
  const form = useForm<{ scope: ApiKeyScope }>({
    resolver: zodResolver(z.object({ scope: scopeSchema(t) })), mode: "onChange", shouldFocusError: false,
    defaultValues: { scope: ALL_DEPLOYMENTS },
  });
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  // The dialog keeps the key it was opened on while it closes. A key opened
  // again starts from its own scope, not from what was left unsaved.
  const [shown, setShown] = useState(apiKey);
  if (apiKey && apiKey !== shown) setShown(apiKey);
  useEffect(() => { if (apiKey) form.reset({ scope: scopeOf(apiKey) }); }, [apiKey, form]);

  const save = async (v: { scope: ApiKeyScope }) => {
    if (!apiKey || savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    try {
      await api.setApiKeyScope(apiKey.prefix, scopeRequest(v.scope));
      message.success(t("scope.saved"));
      onSaved();
    } catch (e) {
      message.error(t("scope.saveFailed", { detail: (e as Error).message }));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  return (
    <Dialog open={!!apiKey} onOpenChange={(next) => { if (!next && !saving) onClose(); }}>
      <DialogContent size="lg" className="flex flex-col" closeButtonLabel={t("actions.close")} closeButtonDisabled={saving}>
        <DialogHeader><DialogTitle>{t("scope.editTitle", { name: shown?.name ?? "" })}</DialogTitle></DialogHeader>
        <form ref={root} noValidate className="flex min-h-0 flex-col" onSubmit={formSubmit(form, () => root.current, save)}>
          <div className="-mx-1 min-h-0 overflow-y-auto px-1 pb-1">
            <FormField control={form.control} name="scope" label={t("scope.label")} description={t("scope.editHelp")}>
              {(field) => <KeyScopeInput value={field.value} onChange={field.onChange} invalid={field["aria-invalid"]} describedBy={field["aria-describedby"]} />}
            </FormField>
          </div>
          <DialogFooter>
            <Button variant="ghost" disabled={saving} onClick={onClose}>{t("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={saving}>{t("actions.save")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
