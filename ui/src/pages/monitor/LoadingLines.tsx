import { Skeleton } from "../../components/ui/skeleton";

/** LoadingLines holds the place of a block that has not been read yet. */
export default function LoadingLines({ rows }: { rows: number }) {
  return (
    <div className="flex flex-col gap-4 py-2">
      {Array.from({ length: rows }, (_, i) => <Skeleton key={i} className={i === rows - 1 ? "h-4 w-3/5" : "h-4 w-full"} />)}
    </div>
  );
}
