import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { apiErrorText } from "../../apiError";
import EmptyState from "../../components/EmptyState";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import { LoadingRows, Veil } from "./Loading";
import type { AnalyticsData } from "./useAnalyticsData";

interface Props<T> {
  query: AnalyticsData<T>;
  isEmpty: (data: T) => boolean;
  /** Extra content under the error message, e.g. the way out of a refused query. */
  errorExtra?: (error: Error) => ReactNode;
  children: (data: T) => ReactNode;
}

// QueryState gives every tab the same four states: loading (a skeleton the
// first time, a veil over the previous answer after), error with retry, empty
// with a hint that statistics only accumulate from the upgrade on, and the
// content itself.
export default function QueryState<T>({ query, isEmpty, errorExtra, children }: Props<T>) {
  const { t } = useTranslation("analytics");
  const { t: tCommon } = useTranslation("common");
  const { data, error, loading, retry } = query;
  if (error) {
    return (
      <Notice
        tone="danger"
        role="alert"
        title={t("state.loadFailed")}
        action={<Button variant="tertiary" size="sm" onClick={retry}>{tCommon("actions.retry")}</Button>}
      >
        {apiErrorText(tCommon, error)}{errorExtra?.(error)}
      </Notice>
    );
  }
  if (!data) return loading ? <LoadingRows /> : null;
  return (
    <Veil loading={loading}>
      {isEmpty(data)
        ? <EmptyState description={<><div>{t("state.empty")}</div><div className="text-label">{t("state.emptyHint")}</div></>} />
        : children(data)}
    </Veil>
  );
}
