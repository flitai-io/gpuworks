import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Skeleton } from "../../components/ui/skeleton";
import { Spinner } from "../../ui-kit/Spinner";

/** LoadingRows holds the place of what is read for the first time. */
export function LoadingRows({ rows = 8 }: { rows?: number }) {
  return (
    <div aria-busy="true" className="flex flex-col gap-4 py-2">
      <Skeleton className="h-4 w-2/5" />
      {Array.from({ length: rows }, (_, i) => <Skeleton key={i} className={i === rows - 1 ? "h-4 w-3/5" : "h-4 w-full"} />)}
    </div>
  );
}

/** Veil keeps the previous answer on the page, greyed and not clickable, while the next is read. */
export function Veil({ loading, children }: { loading: boolean; children: ReactNode }) {
  const { t } = useTranslation("common");
  return (
    <div className="relative" aria-busy={loading}>
      {loading && <div className="absolute inset-x-0 top-24 z-10 flex justify-center"><Spinner label={t("picker.loading")} /></div>}
      <div className={loading ? "pointer-events-none select-none opacity-50" : undefined}>{children}</div>
    </div>
  );
}
