import type { DetectedTemplateChip, GPUPredicate, InferenceSpec, InferenceTemplate, InferenceTemplateChip } from "../api";
import type { OperationType } from "../inferenceApi";
import { operationTypesOf } from "../modelInference";

export function predicateLabel(spec: { gpus: GPUPredicate }) {
  const parts = [spec.gpus.vendor.toUpperCase()];
  if (spec.gpus.cc) parts.push(`CC ${spec.gpus.cc}`);
  if (spec.gpus.name) parts.push(spec.gpus.name);
  if (spec.gpus.arch_id) parts.push(`arch ${spec.gpus.arch_id}`);
  return parts.join(" · ");
}

/** The spec's human-written name in the page's language, falling back to the
 * other language and then to the spec id. The names are catalog data written
 * per locale; nothing here derives a name. */
export function specDisplayName(spec: Pick<InferenceSpec, "name" | "display_name_zh_cn" | "display_name_en">, language: string) {
  const zh = spec.display_name_zh_cn?.trim();
  const en = spec.display_name_en?.trim();
  return (language.toLowerCase().startsWith("zh") ? zh || en : en || zh) || spec.name;
}

export function templateModelOperations(model: InferenceTemplate): OperationType[] {
  return operationTypesOf(model.specs.flatMap((spec) => spec.api?.operations ?? []));
}

/** @deprecated kept for consumers of the pre-operation catalog helper. */

function compactParameterCount(value?: string) {
  if (!value) return "";
  const scale = value.match(/(?:^|\s)(\d+(?:\.\d+)?\s*[BMKT])(?=\s|$|[·(),])/i)?.[1];
  if (scale) return scale.replace(/\s+/g, "").toUpperCase();
  return value.length <= 24 ? value : "";
}

function compactArchitecture(value?: string) {
  if (!value) return "";
  if (/mixture.of.experts|\bmoe\b|routed experts?/i.test(value)) return "moe";
  if (value.length <= 24 && !value.includes(";")) return value;
  if (/conditionalgeneration|vision|multimodal/i.test(value)) return "multimodal";
  if (/causallm/i.test(value)) return "causal LM";
  return "";
}

export function compactModelMetadata(model: InferenceTemplate) {
  return [compactParameterCount(model.parameter_count), compactArchitecture(model.architecture), model.context_length ? `${model.context_length.toLocaleString()} ctx` : ""].filter(Boolean).join(" · ");
}

function normalizeCCValue(cc?: string | number): string {
  if (cc == null || cc === "") return "";
  const num = Number(cc);
  return Number.isFinite(num) && num > 0 ? String(num) : String(cc).trim();
}

export function chipKey(chip: DetectedTemplateChip): string {
  if (chip.key) return chip.key;
  return [chip.vendor.trim().toLowerCase(), chip.name.trim(), chip.cc || "", chip.arch_id?.trim().toLowerCase() || ""].join("\u0000");
}

// Prefers server-supplied display_name (hardwarecatalog.DisplayName). The
// prefix-stripping fallback only formats pre-v1 localStorage entries that lack
// a server display_name and can be retired alongside legacyChipTuple.
export function chipDisplayLabel(chip: Pick<DetectedTemplateChip, "vendor" | "name" | "display_name" | "cc" | "arch_id">): string {
  if (chip.display_name?.trim()) return chip.display_name.trim();
  const rawName = chip.name.trim();
  const shortName = rawName
    .replace(/^NVIDIA\s+/i, "")
    .replace(/^(?:GeForce|Quadro|Tesla)\s+/i, "")
    .replace(/^AMD\s+/i, "")
    .replace(/^Huawei\s+/i, "")
    .replace(/^Ascend\s+/i, "")
    .replace(/^Hygon\s+/i, "")
    .replace(/^Kunlunxin\s+/i, "")
    .replace(/^Apple\s+/i, "")
    .replace(/^vGPU[-_ ]*/i, "vGPU ")
    .replace(/\s+/g, " ")
    .trim();
  const fallbackName = shortName || chip.vendor.trim().toUpperCase() || "GPU";
  const hasConcreteModel = !/^(?:v?gpu(?:\s*[-_]?[0-9]+\s*(?:g|gb|b)?)?|graphics device|3d controller|unknown|generic)$/i.test(fallbackName);
  const label = hasConcreteModel || !chip.cc ? fallbackName : `${fallbackName} · CC ${chip.cc}`;
  return chip.arch_id?.trim() ? `${label} · ${chip.arch_id.trim()}` : label;
}

export function normalizeCatalogChip(chip: InferenceTemplateChip): DetectedTemplateChip {
  return {
    ...(chip.key ? { key: chip.key } : {}),
    vendor: chip.vendor,
    name: chip.name,
    ...(chip.display_name ? { display_name: chip.display_name } : {}),
    cc: chip.cc == null ? undefined : String(chip.cc),
    arch_id: chip.arch_id,
    ...(chip.architecture ? { architecture: chip.architecture } : {}),
  };
}

// Compatibility shim for migrating pre-v1~ NUL-delimited localStorage entries
// and ?chip= URLs into canonical v1~ keys issued by the server. Safe to retire
// once one release cycle has passed and no pre-v1 persisted keys remain.
function legacyChipTuple(chip: Pick<DetectedTemplateChip, "vendor" | "name" | "cc" | "arch_id">): string {
  const normName = chip.name.trim().replace(/^(?:NVIDIA|AMD|Huawei|Ascend|Hygon|Apple|Kunlunxin)\s+/i, "").replace(/\s+/g, " ").toLowerCase();
  return [chip.vendor.trim().toLowerCase(), normName, normalizeCCValue(chip.cc), chip.arch_id?.trim().toLowerCase() || ""].join("\u0000");
}

/**
 * Reconciles locally stored watched chips (v1 array or v2 object) against the
 * latest server catalog and detected fleet GPUs, upgrading canonical keys and
 * deduplicating cards that have since been detected on a live node.
 */
export function reconcileWatchedChips(
  stored: DetectedTemplateChip[],
  catalog: InferenceTemplateChip[],
  detected: DetectedTemplateChip[],
): { watched: DetectedTemplateChip[]; keyMigrations: Record<string, string> } {
  const catalogItems = catalog.map(normalizeCatalogChip);
  const catalogByKey = new Map(catalogItems.map((item) => [chipKey(item), item]));
  const catalogByTuple = new Map(catalogItems.map((item) => [legacyChipTuple(item), item]));
  const detectedKeys = new Set(detected.map(chipKey));
  const detectedTuples = new Set(detected.map(legacyChipTuple));
  const detectedByTuple = new Map(detected.map((item) => [legacyChipTuple(item), item]));

  const watched: DetectedTemplateChip[] = [];
  const seenKeys = new Set<string>();
  const keyMigrations: Record<string, string> = {};

  for (const raw of stored) {
    if (!raw?.vendor || !raw?.name) continue;
    const oldKey = chipKey(raw);
    const tuple = legacyChipTuple(raw);

    if (detectedKeys.has(oldKey) || detectedTuples.has(tuple)) {
      const det = detectedByTuple.get(tuple);
      if (det && chipKey(det) !== oldKey) keyMigrations[oldKey] = chipKey(det);
      continue;
    }

    const catHit = catalogByKey.get(oldKey) ?? catalogByTuple.get(tuple);
    const resolved: DetectedTemplateChip = catHit
      ? { ...catHit }
      : { ...raw, source: raw.source ?? "custom" };
    const nextKey = chipKey(resolved);
    if (nextKey !== oldKey) keyMigrations[oldKey] = nextKey;
    if (seenKeys.has(nextKey)) continue;
    seenKeys.add(nextKey);
    watched.push(resolved);
  }
  return { watched, keyMigrations };
}

/**
 * Maps a URL ?chip= parameter (either canonical v1~ key or legacy NUL-delimited
 * format) onto an entry present in the active chip list.
 */
export function resolveChipURLParam(param: string, chips: DetectedTemplateChip[]): DetectedTemplateChip | undefined {
  if (!param) return undefined;
  const direct = chips.find((chip) => chipKey(chip) === param);
  if (direct) return direct;
  if (param.includes("\u0000")) {
    const [vendor = "", name = "", cc = "", arch_id = ""] = param.split("\u0000");
    const targetTuple = legacyChipTuple({ vendor, name, cc, arch_id });
    return chips.find((chip) => legacyChipTuple(chip) === targetTuple);
  }
  return undefined;
}

export interface EditError { message: string; line?: number }

// Server YAML errors carry a line number and Go decoding noise; keep the
// reason and the line, drop the internals.
export function editErrorOf(raw: string): EditError {
  const line = /line (\d+)/i.exec(raw)?.[1];
  const cleaned = raw
    .replace(/^parse inference catalog YAML:\s*/i, "")
    .replace(/^yaml:\s*/i, "")
    .replace(/^unmarshal errors:\s*/i, "")
    .replace(/\s*in type [A-Za-z0-9_.]+\s*$/i, "")
    .trim();
  return { message: cleaned || raw, line: line ? Number(line) : undefined };
}

// The edited document's target identity: the first top-level model entry.
// Saving retargets the import onto this id, so a change from the loaded
// model_id is what the overwrite confirmation keys on. The server writes the
// models list indented, a hand-written document often does not, so the entry
// is found either right under the "models:" key at any indentation or as an
// unindented list item; whichever comes first in the text wins.
const yamlModelIDValue = String.raw`model_id:\s*(?:"([^"]+)"|'([^']+)'|(\S+))`;
const yamlModelIDPatterns = [
  new RegExp(String.raw`^models:[ \t]*\r?\n(?:[ \t]*(?:#.*)?\r?\n)*[ \t]*-[ \t]+${yamlModelIDValue}`, "m"),
  new RegExp(String.raw`^-[ \t]+${yamlModelIDValue}`, "m"),
];
export function yamlModelID(source: string): string | undefined {
  const matches = yamlModelIDPatterns.map((pattern) => pattern.exec(source)).filter((match): match is RegExpExecArray => match !== null);
  matches.sort((left, right) => left.index - right.index);
  return matches[0]?.slice(1).find(Boolean);
}
