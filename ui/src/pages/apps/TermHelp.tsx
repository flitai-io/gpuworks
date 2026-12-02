import { useTranslation } from "react-i18next";
import { HelpTip } from "../../ui-kit/HelpTip";
import { appsDocsURL } from "./appDisplay";

/** The app terms the console explains where they first appear. */
export type AppTerm = "app" | "instance" | "job" | "jobRun" | "entryMode" | "permission" | "task";

/**
 * TermHelp is the ⓘ beside an app term's first appearance on a page: what
 * the term means, in one or two sentences, and a link to the guide.
 */
export function TermHelp({ term }: { term: AppTerm }) {
  const { t, i18n } = useTranslation("apps");
  const title = t(`terms.${term}.title`);
  const meaning = t(`terms.${term}.meaningHelp`);
  return <HelpTip label={t("terms.label", { term: title })} content={
    <span className="flex flex-col gap-1">
      <span>{meaning}</span>
      <a className="text-fg-brand hover:underline" href={appsDocsURL(i18n.language)} target="_blank" rel="noreferrer">{t("terms.docs")}</a>
    </span>
  } />;
}
