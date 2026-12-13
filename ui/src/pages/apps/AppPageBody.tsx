import type { ReactNode } from "react";
import { PageBody, PageContent } from "../../components/ui/page-layout";

/**
 * AppPageBody is the content panel of the app pages (app center, my apps, an
 * instance, a job run). They lay out with PageLayout className="h-auto": the
 * page grows with its content and the console's document scrolls, as on
 * every other console page. PageBody is made for a layout of fixed height,
 * where it is the scroller (overflow-y: auto, overscroll-behavior: contain);
 * grown to its content it cannot scroll, yet it stays a scroll container
 * whose overscroll-behavior keeps the wheel from reaching the document, so
 * the wheel did nothing over the page and scrolled it only beside the
 * scrollbar. Here the body is no scroll container, and the wheel scrolls the
 * document wherever the pointer is.
 */
export default function AppPageBody({ children }: { children: ReactNode }) {
  return <PageContent><PageBody className="overflow-y-visible overscroll-auto">{children}</PageBody></PageContent>;
}
