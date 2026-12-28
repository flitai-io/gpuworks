import type { ReactNode } from "react";
import { Container, ContainerBody, ContainerHeader } from "../../components/ui/container";
import { cn } from "../../lib/utils";

/**
 * Panel is one block of the page: a title with its controls over a body.
 * flush lets a table reach the edges of the body.
 */
export default function Panel({ title, extra, flush = false, className, children }: {
  title?: ReactNode; extra?: ReactNode; flush?: boolean; className?: string; children: ReactNode;
}) {
  return (
    <Container className={cn("mb-4", className)}>
      {(title || extra) && (
        <ContainerHeader className="min-h-9 py-1">
          <span className="flex min-w-0 flex-wrap items-baseline gap-2 font-semibold text-fg-default">{title}</span>
          {extra}
        </ContainerHeader>
      )}
      {/* A chart's tooltip hangs over the edge of the body, so only a table's is clipped. */}
      <ContainerBody className={flush ? "overflow-hidden p-0" : "overflow-visible"}>{children}</ContainerBody>
    </Container>
  );
}

/** ChartTitle heads a chart: what it shows, its switch, and what the switch hides. */
export function ChartTitle({ children, extra }: { children: ReactNode; extra?: ReactNode }) {
  return (
    <div className="mb-2 flex flex-wrap items-center gap-2">
      <h5 className="m-0 text-title font-semibold text-fg-default">{children}</h5>
      {extra}
    </div>
  );
}

/** Note is the small muted text under a block. */
export function Note({ children, className = "mt-1" }: { children: ReactNode; className?: string }) {
  return <p className={`m-0 text-label text-fg-muted ${className}`}>{children}</p>;
}

/** Field is a filter's name beside its control. */
export function Field({ label, hint, children }: { label: ReactNode; hint?: string; children: ReactNode }) {
  return <div className="flex min-w-0 items-center gap-2"><span className="shrink-0 text-fg-muted" title={hint}>{label}</span>{children}</div>;
}
