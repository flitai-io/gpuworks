import { useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { api, type Credential } from "../../../api";
import { OutboundHostAccess, useOutboundHostAccess } from "../../../components/OutboundHostAccess";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../../../components/ui/input-group";
import { RadioGroup, RadioGroupItem } from "../../../components/ui/radio-group";
import { FormField } from "../../../ui-kit/form/FormField";
import { formSubmit } from "../../../ui-kit/form/submit";
import { HelpTip } from "../../../ui-kit/HelpTip";
import { Notice } from "../../../ui-kit/Notice";
import { SideDrawer } from "../../../ui-kit/SideDrawer";
import { useLoginTests } from "./loginTest";
import { onEnter, showPullError, useSingleRun } from "./pullForm";

/** isSiteToken: a credential without a user name is a model site's token. */
export function isSiteToken(credential: { username: string }): boolean {
  return credential.username === "";
}

/** Match the stored credential normalization and the registry login API alias. */
export function credentialLoginHost(host: string, site: boolean): string {
  const entered = host.trim().toLowerCase().replace(/^https:\/\//, "").replace(/^http:\/\//, "").replace(/\/$/, "");
  const normalized = ["index.docker.io", "registry-1.docker.io", "registry.hub.docker.com"].includes(entered) ? "docker.io" : entered;
  return !site && normalized === "docker.io" ? "registry-1.docker.io" : normalized;
}

type CredentialKind = "registry" | "site";
interface CredentialDraft {
  kind: CredentialKind;
  host: string;
  username: string;
  secret: string;
}

/**
 * CredentialDrawer creates or edits a credential: a registry login (user name
 * and password) or a model site's token (secret only). A new credential first
 * chooses its type; an edit derives it from the stored user name and keeps it. The password is
 * write-only: the server never returns it, so an edit starts with the field
 * empty and an empty value keeps the stored one. "Save and test" stores the
 * login and then tries it against the registry from the server. With
 * registryHost it is the login of that registry and of no other host.
 */
export default function CredentialDrawer({
  credential,
  registryHost,
  onClose,
  onChanged,
}: {
  credential: Credential | null;
  registryHost?: string;
  onClose: () => void;
  onChanged: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const root = useRef<HTMLFormElement>(null);
  const [savedId, setSavedId] = useState<number | null>(credential?.id ?? null);
  const [hadSecret, setHadSecret] = useState(credential?.has_secret ?? false);
  const form = useForm<CredentialDraft>({
    shouldFocusError: false,
    defaultValues: {
      kind: credential && isSiteToken(credential) ? "site" : "registry",
      host: credential?.host ?? registryHost ?? "",
      username: credential?.username ?? "",
      secret: "",
    },
  });
  const site = form.watch("kind") === "site";
  const outboundAccess = useOutboundHostAccess([credentialLoginHost(form.watch("host"), site)]);
  const secretInput = useRef<HTMLInputElement>(null);
  const [revealed, setRevealed] = useState(false);
  const [running, setRunning] = useState<"save" | "test" | null>(null);
  const once = useSingleRun();
  const { results, test } = useLoginTests();
  const testResult = savedId != null ? results[savedId] : undefined;

  // Stores the login (a create the first time, a replace afterwards) and
  // forgets the typed password, then closes, or tries the login and stays.
  const run = (action: "save" | "test") => once(async () => {
    setRunning(action);
    try {
      await formSubmit(form, () => root.current, async (draft) => {
        const body = { host: draft.host.trim(), username: draft.kind === "site" ? "" : draft.username.trim(), secret: draft.secret };
        let saved: Credential;
        try {
          await outboundAccess.authorize();
          saved = savedId != null ? await api.updateCredential(savedId, body) : await api.createCredential(body);
        } catch (err) {
          showPullError(form, draft.kind === "site" ? ["host", "secret"] : ["host", "username", "secret"], t, tCommon, err);
          return;
        }
        setSavedId(saved.id);
        setHadSecret(saved.has_secret);
        form.setValue("secret", "");
        if (secretInput.current) secretInput.current.value = "";
        setRevealed(false);
        onChanged();
        if (action === "save") onClose();
        else await test(saved.id);
      })();
    } finally {
      setRunning(null);
    }
  });
  const busy = running !== null;
  const save = onEnter(() => void run("save"));

  return (
    <SideDrawer
      open
      width={480}
      busy={busy}
      title={credential ? t("pull.credentials.editTitle") : t("pull.credentials.newTitle")}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={busy}>{t("pull.action.cancel")}</Button>
          <Button variant="tertiary" loading={running === "test"} disabled={busy} onClick={() => void run("test")}>{t("pull.credentials.saveAndTest")}</Button>
          <Button loading={running === "save"} disabled={busy} onClick={() => void run("save")}>{t("pull.action.save")}</Button>
        </>
      }
    >
      <form ref={root} noValidate className="flex flex-col gap-4" onSubmit={(event) => event.preventDefault()}>
        <FormField control={form.control} name="kind" label={t("pull.credentials.type")} description={site
          ? <>{t("pull.credentials.typeSiteHint")} <HelpTip content={t("pull.credentials.typeSiteHelp")} /></>
          : t("pull.credentials.typeRegistryHint")}>
          {(field) => (credential || registryHost ? (
            <span className="text-body text-fg-default">{t(site ? "pull.credentials.typeSite" : "pull.credentials.typeRegistry")}</span>
          ) : (
            <RadioGroup aria-label={t("pull.credentials.type")} aria-describedby={field["aria-describedby"]} value={field.value} onValueChange={field.onChange} className="flex flex-wrap gap-x-6 gap-y-2">
              {[
                { value: "registry", label: t("pull.credentials.typeRegistry") },
                { value: "site", label: t("pull.credentials.typeSite") },
              ].map((option) => (
                <label key={option.value} className="inline-flex cursor-pointer items-center gap-2 text-body text-fg-default">
                  <RadioGroupItem value={option.value} aria-label={option.label} />
                  {option.label}
                </label>
              ))}
            </RadioGroup>
          ))}
        </FormField>
        <FormField control={form.control} name="host" label={t("pull.credentials.host")} description={t("pull.credentials.hostHelp")}>
          {(field) => (
            <Input
              {...field}
              autoFocus={!registryHost}
              readOnly={!!registryHost}
              autoComplete="off"
              placeholder={t(site ? "pull.credentials.hostPlaceholderSite" : "pull.credentials.hostPlaceholderRegistry")}
              onKeyDown={save}
            />
          )}
        </FormField>
        <OutboundHostAccess access={outboundAccess} />
        {!site && (
          <FormField
            control={form.control}
            name="username"
            label={t("pull.credentials.username")}
            rules={{ validate: (name, draft) => draft.kind === "site" || name.trim() !== "" || t("pull.credentials.usernameRequired") }}
          >
            {(field) => <Input {...field} autoFocus={!!registryHost} autoComplete="off" onKeyDown={save} />}
          </FormField>
        )}
        <FormField
          control={form.control}
          name="secret"
          label={t(site ? "pull.credentials.token" : "pull.credentials.secret")}
          description={hadSecret ? t(site ? "pull.credentials.tokenKeepHelp" : "pull.credentials.secretKeepHelp") : t(site ? "pull.credentials.tokenHelp" : "pull.credentials.secretHint")}
        >
          {({ value: _secret, ref, ...field }) => (
            <InputGroup>
              {/* A revealed secret is text to the browser: it must not be spellchecked or corrected. */}
              <InputGroupInput
                {...field}
                ref={(node) => { secretInput.current = node; ref(node); }}
                type={revealed ? "text" : "password"}
                autoComplete="new-password"
                spellCheck={false}
                autoCapitalize="off"
                autoCorrect="off"
                placeholder={hadSecret ? t("pull.credentials.secretStored") : undefined}
                onKeyDown={save}
              />
              <InputGroupAddon align="inline-end">
                <InputGroupButton aria-pressed={revealed} onClick={() => setRevealed((current) => !current)}>
                  {revealed ? t("pull.credentials.hideSecret") : t("pull.credentials.showSecret")}
                </InputGroupButton>
              </InputGroupAddon>
            </InputGroup>
          )}
        </FormField>
        <div aria-live="polite" className="text-body text-fg-muted">
          {testResult?.state === "ok" && <Notice tone="success" title={t(site ? "pull.credentials.testOkToken" : "pull.credentials.testOk")} />}
          {testResult?.state === "failed" && <Notice tone="danger" title={testResult.text} />}
          {testResult?.state === "testing" && t("pull.credentials.testing")}
        </div>
        {form.formState.errors.root && <Notice tone="danger" title={form.formState.errors.root.message} />}
      </form>
    </SideDrawer>
  );
}
