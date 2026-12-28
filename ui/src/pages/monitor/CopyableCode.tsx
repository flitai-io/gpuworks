import { useTranslation } from "react-i18next";
import CopyButton from "../../components/CopyButton";

/** CopyableCode is an id in full with a button that copies it; name says which id it is. */
export default function CopyableCode({ text, name }: { text: string; name: string }) {
  const { t } = useTranslation("common");
  return <span><code className="break-all">{text}</code><CopyButton size="xs" className="-my-1 ml-1 align-middle text-fg-brand" text={text} label={t("copy.named", { name })} /></span>;
}
