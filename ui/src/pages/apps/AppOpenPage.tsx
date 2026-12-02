import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, Navigate, useLocation, useParams } from "react-router-dom";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { Result } from "../../ui-kit/Result";
import { Spinner } from "../../ui-kit/Spinner";
import { APIError } from "../../apiError";
import { AppPageProblems, openAppPage, type AppPageOpen } from "../../appOpenApi";
import AppProblems from "./AppProblems";
import { appErrorText } from "./appDisplay";
import { appInstancePath } from "./appEntry";

const LIST_PATH = "/apps/instances";

/**
 * The instance page's address for an opened page: the page (when named) and
 * the parameters the link carried, which the instance page checks again.
 */
export function openedPageAddress(opened: AppPageOpen, page: string | undefined, search: string): string {
  const params = new URLSearchParams();
  if (page) params.set("page", page);
  for (const [name, value] of new URLSearchParams(search)) params.append(name, value);
  const query = params.toString();
  return `${appInstancePath(opened.instance.id)}${query ? `?${query}` : ""}`;
}

/**
 * AppOpenPage resolves the address apps link to (with target="_top" from
 * inside an embedded app), /apps/open/<name>[/<page>]?<parameters>: the
 * server checks the name, the page and its parameters and answers which
 * instance it is, and the console goes on to that instance's page with the
 * page and parameters in its address. A refusal shows its code, what is
 * wrong, and the way back to the instances.
 */
export default function AppOpenPage() {
  const { t } = useTranslation("apps");
  const { name = "", page } = useParams();
  const { search } = useLocation();
  const [opened, setOpened] = useState<AppPageOpen>();
  const [failure, setFailure] = useState<unknown>();
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let alive = true;
    setOpened(undefined);
    setFailure(undefined);
    openAppPage(name, page, search).then((got) => { if (alive) setOpened(got); })
      .catch((error) => { if (alive) setFailure(error); });
    return () => { alive = false; };
  }, [name, page, search, attempt]);

  if (opened) return <Navigate replace to={openedPageAddress(opened, page, search)} />;
  if (failure === undefined) return <Spinner label={t("open.opening")} />;

  const error = failure instanceof AppPageProblems ? failure.error : failure;
  const code = error instanceof APIError ? error.code : "";
  const refused = error instanceof APIError && error.status < 500;
  if (!refused) {
    return (
      <Notice tone="danger" role="alert" title={t("open.failed")}
        action={<Button variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>{t("retry")}</Button>}>
        {appErrorText(t, error)}
      </Notice>
    );
  }
  return (
    <Result
      title={t("open.refused")}
      description={
        <span className="flex flex-col items-center gap-2">
          <span>{appErrorText(t, error)}</span>
          {failure instanceof AppPageProblems && <AppProblems problems={failure.problems} />}
          {code && <code className="text-label text-fg-subtle">{code}</code>}
        </span>
      }
      actions={<Button asChild variant="secondary"><Link to={LIST_PATH}>{t("instancePage.back")}</Link></Button>}
    />
  );
}
