import type { ReactNode } from "react";
import { Card, CardContent, CardHeader, CardTitle } from "../../components/ui/card";
import { cn } from "../../lib/utils";

/** Panel is one framed block of a monitor page; compact is for the summary rows on top of the service page. */
export default function Panel({ title, compact = false, className, children, ...rest }: {
  title?: ReactNode; compact?: boolean; className?: string; children: ReactNode; "data-testid"?: string;
}) {
  return (
    <Card {...rest} className={cn("border border-border", compact && "pb-2", className)}>
      {title != null && <CardHeader><CardTitle>{title}</CardTitle></CardHeader>}
      <CardContent className={compact ? "px-3 pt-2" : undefined}>{children}</CardContent>
    </Card>
  );
}
