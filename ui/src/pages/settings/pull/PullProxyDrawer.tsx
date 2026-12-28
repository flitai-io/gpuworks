import { HelpTip } from "../../../ui-kit/HelpTip";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { api, type PullProxy, type PullProxyRequest } from "../../../api";
import { parseRequirementPicks, requirementPicks, validateRequirementPicks } from "../../../nodes/nodeRequirements";
import { Button } from "../../../components/ui/button";
import { Checkbox } from "../../../components/ui/checkbox";
import { Input } from "../../../components/ui/input";
import { AutoTextarea } from "../../../ui-kit/AutoTextarea";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import { PasswordInput } from "../../../ui-kit/PasswordInput";
import { SideDrawer } from "../../../ui-kit/SideDrawer";
import NodeRequirementsSelect from "./NodeRequirementsSelect";
import { CheckboxField, showPullError, useSingleRun } from "./pullForm";

/** Fields carry the server's own names, so a refusal finds its field. */
interface ProxyDraft {
  http_proxy: string;
  https_proxy: string;
  no_proxy: string;
  username: string;
  password: string;
  clear_password: boolean;
  requirements: string[];
  /** null until chosen: a new entry without node requirements also serves the management node. */
  control_plane: boolean | null;
  note: string;
}
const FORM_FIELDS = ["http_proxy", "https_proxy", "no_proxy", "username", "password", "requirements", "note", "control_plane"] as const;

/**
 * PullProxyDrawer creates or edits one proxy entry. The stored password is
 * never shown: on edit an empty password field keeps it, and the clear
 * checkbox removes it. What the server refuses comes back as a product error
 * and is shown at the field it belongs to.
 */
export default function PullProxyDrawer({
  proxy,
  onClose,
  onSaved,
}: {
  proxy: PullProxy | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tNodes } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const form = useForm<ProxyDraft>({
    shouldFocusError: false,
    defaultValues: {
      http_proxy: proxy?.http_proxy ?? "",
      https_proxy: proxy?.https_proxy ?? "",
      no_proxy: proxy?.no_proxy ?? "",
      username: proxy?.username ?? "",
      password: "",
      clear_password: false,
      requirements: requirementPicks(proxy?.node_requirements),
      control_plane: proxy ? proxy.control_plane : null,
      note: proxy?.note ?? "",
    },
  });
  const once = useSingleRun();
  const saving = form.formState.isSubmitting;
  const clearPassword = form.watch("clear_password");
  const servesManagement = (draft: Pick<ProxyDraft, "control_plane" | "requirements">) => draft.control_plane ?? draft.requirements.length === 0;
  const stored = Boolean(proxy?.has_password);

  const save = () => once(form.handleSubmit(async (draft) => {
    const body: PullProxyRequest = {
      http_proxy: draft.http_proxy.trim(),
      https_proxy: draft.https_proxy.trim(),
      no_proxy: draft.no_proxy.trim(),
      username: draft.username.trim(),
      control_plane: servesManagement(draft),
      note: draft.note.trim(),
      node_requirements: parseRequirementPicks(draft.requirements).requirements,
    };
    // Omitted keeps the stored password; "" removes it.
    if (draft.clear_password) body.password = "";
    else if (draft.password !== "") body.password = draft.password;
    try {
      if (proxy) await api.updatePullProxy(proxy.id, body);
      else await api.createPullProxy(body);
      onSaved();
    } catch (err) {
      showPullError(form, FORM_FIELDS, t, tCommon, err);
    }
  }, (errors) => {
    if (errors.requirements) form.setFocus("requirements");
  }));

  return (
    <SideDrawer
      open
      width={560}
      busy={saving}
      title={proxy ? t("pull.proxies.editTitle") : t("pull.proxies.newTitle")}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={saving}>{t("pull.action.cancel")}</Button>
          <Button loading={saving} onClick={() => void save()}>{t("pull.action.save")}</Button>
        </>
      }
    >
      <form noValidate className="flex flex-col gap-4" onSubmit={(event) => event.preventDefault()}>
        <FormField control={form.control} name="http_proxy" label={t("pull.proxies.httpProxy")} description={t("pull.proxies.httpProxyHint")}>
          {(field) => <Input {...field} autoFocus autoComplete="off" placeholder="http://proxy.corp.example:3128" />}
        </FormField>
        <FormField control={form.control} name="https_proxy" label={t("pull.proxies.httpsProxy")} description={t("pull.proxies.httpsProxyHint")}>
          {(field) => <Input {...field} autoComplete="off" placeholder="http://proxy.corp.example:3128" />}
        </FormField>
        <FormField control={form.control} name="no_proxy" label={t("pull.proxies.noProxy")} description={<>{t("pull.proxies.noProxyHint")} <HelpTip content={t("pull.proxies.noProxyHelp")} /></>}>
          {(field) => <Input {...field} autoComplete="off" placeholder="localhost,10.0.0.0/8,.corp" />}
        </FormField>
        <FormField control={form.control} name="username" label={t("pull.proxies.username")}>
          {(field) => <Input {...field} autoComplete="off" />}
        </FormField>
        <FormField
          control={form.control}
          name="password"
          label={t("pull.proxies.password")}
          description={stored ? (clearPassword ? t("pull.proxies.passwordClearedHelp") : t("pull.proxies.passwordKeepHelp")) : undefined}
        >
          {({ value: _password, ...field }) => <PasswordInput key={String(clearPassword)} {...field} autoComplete="new-password" disabled={clearPassword} />}
        </FormField>
        {/* Outside the field: inside it the box would take the password's name. */}
        {stored && (
          <label className="-mt-2 inline-flex w-fit cursor-pointer items-center gap-2 text-body text-fg-default">
            <Checkbox
              checked={clearPassword}
              onCheckedChange={(checked) => { form.setValue("clear_password", checked === true); if (checked) form.setValue("password", ""); }}
            />
            {t("pull.proxies.clearPassword")}
          </label>
        )}
        <FormField
          control={form.control}
          name="requirements"
          label={t("pull.rules.nodes")}
          rules={{ validate: (picks) => validateRequirementPicks(picks, tNodes) }}
        >
          {({ id, ref, value, ...field }) => (
            <NodeRequirementsSelect ref={ref} id={id} ariaLabel={t("pull.rules.nodes")} value={value}
              onChange={(next) => form.setValue("requirements", next, { shouldDirty: true, shouldValidate: true })}
              aria-invalid={field["aria-invalid"]} aria-describedby={field["aria-describedby"]} />
          )}
        </FormField>
        <CheckboxField control={form.control} name="control_plane" label={t("pull.proxies.controlPlaneLabel")} description={<>{t("pull.proxies.controlPlaneHint")} <HelpTip content={t("pull.proxies.controlPlaneHelp")} /></>} checked={servesManagement(form.watch())} />
        <FormField control={form.control} name="note" label={t("pull.proxies.note")}>
          {(field) => <AutoTextarea {...field} minRows={2} maxRows={6} placeholder={t("pull.proxies.notePlaceholder")} />}
        </FormField>
        {form.formState.errors.root && <Notice tone="danger" title={form.formState.errors.root.message} />}
      </form>
    </SideDrawer>
  );
}
