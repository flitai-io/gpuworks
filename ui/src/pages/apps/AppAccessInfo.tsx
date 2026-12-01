import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import CopyButton from "../../components/CopyButton";
import { Notice } from "../../ui-kit/Notice";
import { confirm, message } from "../../ui-kit/feedback";
import { appsApi, type AppInstanceDetail } from "../../appsApi";
import { appErrorText } from "./appDisplay";

/**
 * AppAccessInfo shows how the app reaches the deployed models: the gateway
 * address inside its container and its key, masked until revealed (which
 * asks the server for it). Resetting the key asks first: the old one stops
 * working and the container is recreated with the new one.
 */
export default function AppAccessInfo({ instance, onChanged }: { instance: AppInstanceDetail; onChanged: () => void }) {
  const { t } = useTranslation("apps");
  const [key, setKey] = useState<string>();
  const [shown, setShown] = useState(false);
  const [revealing, setRevealing] = useState(false);
  const [revealError, setRevealError] = useState<string>();
  const [generation, setGeneration] = useState(0);
  const access = instance.access;

  // A revealed key is stale once it was reset or another instance is shown.
  useEffect(() => {
    setKey(undefined);
    setShown(false);
    setRevealError(undefined);
  }, [instance.id, generation]);

  const toggle = async () => {
    if (shown) { setShown(false); return; }
    if (key) { setShown(true); return; }
    setRevealing(true);
    setRevealError(undefined);
    try {
      const answer = await appsApi.revealKey(instance.id);
      setKey(answer.key);
      setShown(true);
    } catch (error) {
      setRevealError(appErrorText(t, error));
    } finally {
      setRevealing(false);
    }
  };

  const reset = () => confirm({
    title: t("confirm.resetKeyTitle", { name: instance.name }),
    content: <p>{t("confirm.resetKeyContent")}</p>,
    okText: t("actions.resetKey"),
    okButtonProps: { danger: true },
    onOk: async () => {
      try {
        await appsApi.resetKey(instance.id);
      } catch (error) {
        throw new Error(appErrorText(t, error));
      }
      setGeneration((n) => n + 1);
      message.success(t("done.resetKey", { name: instance.name }));
      onChanged();
    },
  });

  if (!access) return <p className="text-fg-muted">{t("details.noAccess")}</p>;
  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <span className="text-fg-muted">{t("details.gatewayURL")}</span>
        <span className="flex min-w-0 items-center gap-1">
          <code className="break-all">{access.gateway_url}</code>
          <CopyButton text={access.gateway_url} label={t("details.copyGatewayURL")} success={t("details.copied")} size="small" />
        </span>
      </div>
      <div className="flex flex-col gap-1">
        <span className="text-fg-muted">{t("details.gatewayKey")}</span>
        <span className="flex min-w-0 flex-wrap items-center gap-1">
          <code data-testid="app-gateway-key" className="break-all">{shown && key ? key : access.gateway_key_masked}</code>
          <Button variant="ghost" size="sm" loading={revealing} onClick={() => void toggle()}>{shown ? t("details.hideKey") : t("details.showKey")}</Button>
          <CopyButton text={() => key ?? ""} label={t("details.copyKey")} success={t("details.copied")} size="small" disabled={!key} />
          <Button variant="ghost" size="sm" onClick={reset}>{t("actions.resetKey")}</Button>
        </span>
        <span className="text-label text-fg-muted">{t("details.keyNote", { name: instance.name })}</span>
        {revealError && <Notice tone="danger" role="alert" title={revealError} />}
      </div>
    </div>
  );
}
