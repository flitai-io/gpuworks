import { useIcon } from "../lib/icon-context";
export function Spinner({ label }: { label: string }) {
  const LoadingIcon = useIcon("loader");
  return <span role="status" className="inline-flex items-center gap-2 text-fg-muted"><LoadingIcon size={14} aria-hidden="true" className="motion-safe:animate-spin" /><span>{label}</span></span>;
}
