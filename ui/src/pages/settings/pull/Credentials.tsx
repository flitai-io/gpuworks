import { TableAction } from "@/components/resourceTable/TableAction";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import { api, usePolling, type Credential } from "../../../api";
import type { ResourceColumn } from "../../../components/resourceTable/ResourceTable";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { HelpTip } from "../../../ui-kit/HelpTip";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { message } from "../../../ui-kit/feedback";
import { EntryActions, PullList, WRAP_CELL } from "./PullList";
import CredentialDrawer, { isSiteToken } from "./CredentialDrawer";
import { useStoredLoginTest } from "./useStoredLoginTest";
import { pullErrorText } from "./pullFormat";

/**
 * Credentials lists the stored credentials: registry logins and model-site
 * tokens (a token has no user name). A secret is never shown - only whether
 * one is stored. A credential is handed to a node for the length of a pull and
 * then removed again; "Test login" tries it from the server.
 */
export default function Credentials() {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const credentialsQuery = usePolling(() => api.credentials(), 0, []);
  const [editing, setEditing] = useState<Credential | "new" | null>(null);
  const [actionError, setActionError] = useState("");
  const { results, busy: testBusy, testLogin, access } = useStoredLoginTest();

  const remove = async (credential: Credential) => {
    setActionError("");
    try {
      await api.deleteCredential(credential.id);
      message.success(t("pull.credentials.deleted"));
      await credentialsQuery.refetch();
    } catch (err) {
      setActionError(pullErrorText(t, tCommon, err));
    }
  };

  const columns: ResourceColumn<Credential>[] = [
    {
      key: "type", title: t("pull.credentials.type"), width: 130,
      render: (_: unknown, credential) => (isSiteToken(credential) ? t("pull.credentials.typeSite") : t("pull.credentials.typeRegistry")),
    },
    { key: "host", title: t("pull.credentials.host"), width: 240, className: WRAP_CELL, render: (host: string) => <code className="font-mono text-body">{host}</code> },
    { key: "username", title: t("pull.credentials.username"), width: 140, className: WRAP_CELL, render: (username: string) => username || "—" },
    {
      key: "has_secret", title: t("pull.credentials.secret"), width: 110,
      render: (has: boolean) => (has
        ? <Badge size="sm" status="success">{t("pull.credentials.secretStored")}</Badge>
        : <Badge size="sm" status="warning">{t("pull.credentials.secretMissing")}</Badge>),
    },
    {
      key: "test", title: t("pull.credentials.lastTest"), width: 220, className: WRAP_CELL,
      render: (_: unknown, credential) => {
        const result = results[credential.id];
        if (!result) return <span className="text-fg-muted">—</span>;
        if (result.state === "testing") return <span className="text-fg-muted">{t("pull.credentials.testing")}</span>;
        if (result.state === "ok") return <Badge size="sm" status="success">{t(isSiteToken(credential) ? "pull.credentials.testOkToken" : "pull.credentials.testOk")}</Badge>;
        return <span className="text-fg-danger" role="alert">{result.text}</span>;
      },
    },
    {
      key: "actions", role: "actions", title: t("pull.rules.actions"), width: 130,
      render: (_: unknown, credential) => {
        const busy = testBusy || results[credential.id]?.state === "testing";
        return <EntryActions
          before={(
            <TableAction icon="networks" label={t("pull.credentials.testFor", { host: credential.host })}
              disabled={!credential.has_secret || busy}
              hint={!credential.has_secret ? t("pull.credentials.secretMissing") : busy ? t("rowBusy") : undefined}
              onClick={() => { setActionError(""); void testLogin(credential); }} />
          )}
          onEdit={() => setEditing(credential)}
          deleteLabel={t("pull.credentials.deleteFor", { host: credential.host })}
          confirmTitle={t("pull.credentials.deleteConfirm", { host: credential.host })}
          confirmBody={t("pull.credentials.deleteConfirmBody")}
          onDelete={() => remove(credential)}
        />;
      },
    },
  ];

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <p className="min-w-0 text-body text-fg-muted">{t("pull.credentials.intro")} <HelpTip content={t("pull.credentials.introHelp")} /></p>
        <Button leadingIcon={ConsoleIcon.add} onClick={() => setEditing("new")}>{t("pull.credentials.new")}</Button>
      </div>
      <PullList<Credential>
        tableId="pull-credentials"
        label={t("pull.credentials.tableLabel")}
        empty={t("pull.credentials.empty")}
        columns={columns}
        data={credentialsQuery.data?.items ?? []}
        query={credentialsQuery}
        actionError={actionError}
        onDismissError={() => setActionError("")}
      />
      {editing && (
        <CredentialDrawer
          credential={editing === "new" ? null : editing}
          onClose={() => setEditing(null)}
          onChanged={() => void credentialsQuery.refetch()}
        />
      )}
      {access}
    </div>
  );
}
