import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling } from "../../../api";
import { apiErrorText } from "../../../apiError";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import CredentialDrawer from "../pull/CredentialDrawer";
import { useStoredLoginTest } from "../pull/useStoredLoginTest";
import PolicyCard, { type PolicyProps } from "./PolicyCard";
import RegistryLogin from "./RegistryLogin";
import { usePolicyForm } from "./usePolicyForm";

/**
 * Where users may push the images they saved, so that every node can start from
 * them, and the login for it: the credential of that host, which is stored once
 * for pulls and pushes and edited here as well as in the list of credentials.
 */
export default function ImageRepositoryCard({ policy, save }: PolicyProps) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const form = usePolicyForm<{ image_repository: string }>({ image_repository: policy.image_repository });
  const host = policy.image_repository_login_host;
  const credentials = usePolling(async () => (host ? (await api.credentials()).items : []), 0, [host]);
  const credential = credentials.data?.find((one) => one.host === host) ?? null;
  const [editing, setEditing] = useState(false);
  const { results, busy, testLogin, access } = useStoredLoginTest();
  const unsaved = form.formState.isDirty;
  return (
    <>
      <PolicyCard title={t("computeContainers.repository.title")} description={t("computeContainers.repository.description")} form={form}
        onSave={({ image_repository }) => save({ image_repository: image_repository.trim() })}>
        <FormField control={form.control} name="image_repository" label={t("computeContainers.repository.address")} description={t("computeContainers.repository.addressHelp")}>
          {(binding) => <Input {...binding} placeholder="registry.example.com/team/saved" />}
        </FormField>
        {unsaved && <span className="text-fg-muted">{t("computeContainers.repository.loginAfterSave")}</span>}
        {!unsaved && host && credentials.error && (
          <Notice tone="danger" role="alert" title={t("computeContainers.repository.loginUnknown")} action={<Button onClick={() => void credentials.refetch()}>{tCommon("actions.retry")}</Button>}>
            {apiErrorText(tCommon, credentials.error)}
          </Notice>
        )}
        {!unsaved && host && !credentials.error && (credential || !credentials.loading) && (
          <RegistryLogin host={host} credential={credential} result={credential ? results[credential.id] : undefined} busy={busy}
            onEdit={() => setEditing(true)} onTest={(one) => void testLogin(one)} />
        )}
      </PolicyCard>
      {/* Outside the card's form, which would take the drawer's events for its own. */}
      {editing && <CredentialDrawer credential={credential} registryHost={host} onClose={() => setEditing(false)} onChanged={() => void credentials.refetch()} />}
      {access}
    </>
  );
}
