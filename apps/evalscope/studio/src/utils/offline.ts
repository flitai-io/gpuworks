import type { StudioInfo } from "../api/types";

/** Pack name the command writes; the import form accepts it as a cache pack (see README.md). */
export const OFFLINE_PACK = "evalscope-datasets.tar.gz";

/**
 * The image to run `prepare-offline` with: the one this server runs (`info.offline.image`), else
 * the published name for its EvalScope version and revision.
 */
export function offlineImage(info: StudioInfo | undefined): string {
  if (info?.offline.image) return info.offline.image;
  if (info?.image_revision) return `gpuworks/evalscope:${info.evalscope_version}-${info.image_revision}`;
  return "gpuworks/evalscope:<tag>";
}

/** One command that downloads the benchmarks' datasets into a cache pack in the current directory. */
export function prepareOfflineCommand(image: string, benchmarks: string[]): string {
  const names = benchmarks.length ? benchmarks.join(" ") : "<benchmark ...>";
  return `docker run --rm -v "$PWD:/out" ${image} evalscope-studio prepare-offline ${names} -o /out/${OFFLINE_PACK}`;
}

/**
 * Benchmark names of a `spec.dataset_offline` issue: the server sends
 * `missing: [{benchmark, dataset_id, command}]`; a plain name list (or a comma-separated string) is accepted too.
 */
export function offlineMissing(params: Record<string, unknown> | null | undefined): string[] {
  const raw = params?.missing;
  const names: string[] = [];
  if (Array.isArray(raw)) {
    for (const m of raw) {
      if (typeof m === "string") names.push(m);
      else if (m && typeof m === "object" && typeof (m as { benchmark?: unknown }).benchmark === "string")
        names.push((m as { benchmark: string }).benchmark);
    }
  } else if (typeof raw === "string") {
    names.push(...raw.split(/[,\s]+/));
  }
  return [...new Set(names.map((n) => n.trim()).filter(Boolean))];
}
