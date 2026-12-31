import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import type { Credential } from "../../../api";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { Notice } from "../../../ui-kit/Notice";
import { isSiteToken } from "../pull/CredentialDrawer";
import type { LoginTestState } from "../pull/loginTest";

/** Whether pushes to a registry have a login, and the ways to give it one and to try it. */
export default function RegistryLogin({ host, credential, result, busy, onEdit, onTest }: {
  host: string;
  credential: Credential | null;
  result?: LoginTestState;
  busy: boolean;
  onEdit: () => void;
  onTest: (credential: Credential) => void;
}) {
  const { t } = useTranslation("settings");
  const title = t("computeContainers.repository.login", { host });
  let state = (
    <div className="flex flex-wrap items-center gap-3">
      <Badge size="sm" status="warning">{t("computeContainers.repository.loginNone")}</Badge>
      <span className="text-fg-muted">{t("computeContainers.repository.loginNoneHelp")}</span>
      <Button variant="secondary" size="sm" onClick={onEdit}>{t("pull.credentials.new")}</Button>
    </div>
  );
  if (credential && isSiteToken(credential)) {
    state = (
      <Notice tone="warning" title={t("computeContainers.repository.loginToken")}>
        <Link to="/settings#pull-credentials" className="text-fg-brand underline underline-offset-2">{t("computeContainers.repository.loginOpenCredentials")}</Link>
      </Notice>
    );
  } else if (credential) {
    const testing = busy || result?.state === "testing";
    state = (
      <>
        <div className="flex flex-wrap items-center gap-3">
          <Badge size="sm" status="success">{t("computeContainers.repository.loginReady")}</Badge>
          <span className="text-fg-default">{t("computeContainers.repository.loginUser", { username: credential.username })}</span>
          <Button variant="secondary" size="sm" disabled={testing} onClick={onEdit}>{t("pull.credentials.editTitle")}</Button>
          <Button variant="secondary" size="sm" loading={testing} disabled={testing || !credential.has_secret} onClick={() => onTest(credential)}>{t("pull.credentials.test")}</Button>
        </div>
        <div aria-live="polite">
          {result?.state === "ok" && <Notice tone="success" title={t("pull.credentials.testOk")} />}
          {result?.state === "failed" && <Notice tone="danger" title={result.text} />}
        </div>
      </>
    );
  }
  return (
    <div role="group" aria-label={title} className="flex flex-col gap-2">
      <span className="text-body font-medium text-fg-default">{title}</span>
      {state}
      <span className="text-fg-muted">{t("computeContainers.repository.loginHelp")}</span>
    </div>
  );
}
