import { useTranslation } from "react-i18next";
import { HelpTip } from "../../ui-kit/HelpTip";

// InfoTitle is a card/chart title followed by an info icon whose tooltip
// defines the metric precisely (what is measured, over which window, and how
// the quantiles are combined). The icon's accessible name carries the title,
// so assistive tech and tests can tell the explanations apart.
export default function InfoTitle({ title, help }: { title: string; help: string }) {
  const { t } = useTranslation("monitoring");
  return (
    <span className="inline-flex items-center gap-1.5">
      <span>{title}</span>
      <span className="inline-flex" title={help}><HelpTip label={t("deployment.helpIcon", { title })} content={help} /></span>
    </span>
  );
}
