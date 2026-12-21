import { useState } from "react";
import { useTranslation } from "react-i18next";
import CopyButton from "./CopyButton";
import { Button } from "./ui/button";
import { Field, FieldLabel } from "./ui/field";
import { Input } from "./ui/input";
import { Notice } from "../ui-kit/Notice";

// The app defaults bare addresses to HTTPS. Only the exact IPv4 loopback
// address can carry a cleartext registration through an ADB reverse tunnel.
export function androidAddress(raw: string) {
  const input = raw.trim();
  if (!input || /[\\?#@\s]/.test(input)) return;
  try {
    const url = new URL(input.includes("://") ? input : "https://" + input);
    if (url.port === "0" || !url.hostname) return;
    if (url.protocol === "https:") return { server: url.href.replace(/\/+$/, "") };
    if (url.protocol !== "http:" || url.hostname !== "127.0.0.1") return;
    const port = url.port || "80";
    return { server: url.href.replace(/\/+$/, ""), command: `adb reverse --no-rebind tcp:${port} tcp:${port}` };
  } catch {
    return;
  }
}

export default function AndroidEnrollment({ value, onChange, token, busy, create }: {
  value: string;
  onChange: (url: string) => void;
  token: string;
  busy: boolean;
  create: () => void;
}) {
  const { t } = useTranslation("nodes");
  const [visible, setVisible] = useState(false);
  const address = androidAddress(value);
  return <>
    <Field>
      <FieldLabel>{t("add.android.address")}</FieldLabel>
      <div className="flex items-center gap-2">
        <Input aria-label={t("add.android.address")} value={token && address ? address.server : value}
          readOnly={!!token || busy} onChange={event => onChange(event.target.value)} />
        {address && <CopyButton text={address.server} label={t("add.android.copyAddress")} />}
      </div>
    </Field>
    {!address && <Notice tone="warning" title={t("add.android.invalid")} />}
    {address?.command && <Notice tone="info" title={t("add.android.adb")}>
      <div className="flex items-center gap-2">
        <code className="break-all">{address.command}</code>
        <CopyButton text={address.command} label={t("add.copyCommand")} />
      </div>
    </Notice>}
    <p className="m-0">{t("add.android.instructions")}</p>
    {!token ? <div><Button variant="primary" disabled={!address || busy} loading={busy} onClick={create}>
      {t("add.android.create")}
    </Button></div> : <>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="neutral" onClick={() => setVisible(v => !v)}>{t(visible ? "add.android.hide" : "add.android.show")}</Button>
        <CopyButton type="primary" text={token} label={t("add.android.copy")}>{t("add.android.copy")}</CopyButton>
      </div>
      {visible && <code className="break-all select-all">{token}</code>}
      <Notice tone="warning" title={t("add.android.private")} />
    </>}
  </>;
}
