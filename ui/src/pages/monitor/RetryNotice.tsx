import { useTranslation } from "react-i18next";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";

/** RetryNotice says what could not be read and why, and reads it again. */
export default function RetryNotice({ title, reason, onRetry, className }: { title: string; reason: string; onRetry: () => void; className?: string }) {
  const { t } = useTranslation("common");
  return (
    <Notice tone="danger" className={className} title={title} action={<Button size="sm" variant="tertiary" onClick={onRetry}>{t("actions.retry")}</Button>}>
      {reason}
    </Notice>
  );
}
