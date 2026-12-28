import type { NodeRequirementsMap } from "../api";

// Matches internal/server/nodelabel.Domain: keys in the reserved namespace
// (gpuworks.ai/... or *.gpuworks.ai/...) are system labels, which never carry
// an empty value (internal/server/nodelabel/requirements.go validSystemValue).
const SYSTEM_DOMAIN = "gpuworks.ai";

function isReservedSystemKey(key: string): boolean {
  const slash = key.indexOf("/");
  if (slash < 0) return false;
  const domain = key.slice(0, slash).trim().toLowerCase();
  return domain === SYSTEM_DOMAIN || domain.endsWith(`.${SYSTEM_DOMAIN}`);
}

export interface RequirementParseResult {
  requirements: NodeRequirementsMap;
  invalid: string[];
}

export type RequirementErrorTranslator = (
  key: "labels.invalidFormat" | "labels.invalidSeparator",
  options?: Record<string, unknown>,
) => string;

/** requirementPicks flattens a node selector into the "key=value" picks a selector control shows. */
export function requirementPicks(requirements: NodeRequirementsMap | undefined): string[] {
  return Object.entries(requirements ?? {}).flatMap(([key, values]) => values.map((value) => `${key}=${value}`));
}

type ParsedPick = { key: string; value: string } | { invalid: string };

function parseOneRequirementPick(item: unknown): ParsedPick {
  if (typeof item !== "string") return { invalid: String(item) };
  const raw = item.trim();
  if (!raw) return { invalid: item };
  const split = raw.indexOf("=");
  if (split <= 0) return { invalid: raw };
  const key = raw.slice(0, split).trim();
  const value = raw.slice(split + 1).trim();
  if (!key || (isReservedSystemKey(key) && !value)) return { invalid: raw };
  return { key, value };
}

/**
 * parseRequirementPicks turns "key=value" picks into node requirements without
 * silently dropping malformed entries. Values of one key are alternatives.
 *
 * Follows backend nodelabel.NormalizeRequirements: written labels may have an
 * empty value ("pool=" -> { pool: [""] }), while system keys in the reserved
 * gpuworks.ai namespace require a non-empty value. Any entry without "=", with
 * an empty key, or with an empty system value is returned in `invalid`.
 */
export function parseRequirementPicks(values: unknown): RequirementParseResult {
  const byKey = new Map<string, string[]>();
  const invalid: string[] = [];
  if (!Array.isArray(values)) return { requirements: {}, invalid };
  for (const item of values) {
    const parsed = parseOneRequirementPick(item);
    if ("invalid" in parsed) {
      invalid.push(parsed.invalid);
      continue;
    }
    const existing = byKey.get(parsed.key) ?? [];
    if (!existing.includes(parsed.value)) byKey.set(parsed.key, [...existing, parsed.value]);
  }
  return { requirements: Object.fromEntries(byKey), invalid };
}

/** requirementPicksError returns the localized format error when any pick is invalid, or undefined. */
export function requirementPicksError(picks: unknown, tNodes: RequirementErrorTranslator): string | undefined {
  const { invalid } = parseRequirementPicks(picks);
  if (invalid.length === 0) return undefined;
  return tNodes("labels.invalidFormat", { items: invalid.join(tNodes("labels.invalidSeparator")) });
}

/** validateRequirementPicks adapts requirementPicksError for react-hook-form rules. */
export function validateRequirementPicks(picks: unknown, tNodes: RequirementErrorTranslator): true | string {
  return requirementPicksError(picks, tNodes) ?? true;
}

export interface PlacementLabelsParseResult {
  labels: Record<string, string>;
  invalid: string[];
  duplicateKeys: string[];
}

export type PlacementLabelsErrorTranslator = (
  key: "labels.invalidFormat" | "labels.invalidSeparator" | "labels.duplicate",
  options?: Record<string, unknown>,
) => string;

/** nodeLabelPicks reads form state (lossless string[] or legacy Record<string, string>) as raw picks. */
export function nodeLabelPicks(value: unknown): string[] {
  if (Array.isArray(value)) return value.map((item) => (typeof item === "string" ? item : String(item)));
  if (value && typeof value === "object") {
    return Object.entries(value as Record<string, unknown>).map(([key, val]) => `${key}=${String(val ?? "")}`);
  }
  return [];
}

/**
 * parseNodeLabelPicks validates raw "key=value" placement picks using the
 * shared parseOneRequirementPick rules and flags duplicate keys in one pass,
 * preserving malformed tokens instead of rewriting or dropping them.
 */
export function parseNodeLabelPicks(value: unknown): PlacementLabelsParseResult {
  const picks = nodeLabelPicks(value);
  const byKey = new Map<string, string>();
  const invalid: string[] = [];
  const duplicates = new Set<string>();
  for (const item of picks) {
    const parsed = parseOneRequirementPick(item);
    if ("invalid" in parsed) {
      invalid.push(parsed.invalid);
      continue;
    }
    if (byKey.has(parsed.key)) duplicates.add(parsed.key);
    else byKey.set(parsed.key, parsed.value);
  }
  const duplicateKeys = [...duplicates];
  const labels: Record<string, string> = invalid.length === 0 && duplicateKeys.length === 0
    ? Object.fromEntries(byKey)
    : {};
  return { labels, invalid, duplicateKeys };
}

/** placementLabelsError returns the localized format or duplicate-key error, or undefined when valid. */
export function placementLabelsError(value: unknown, tNodes: PlacementLabelsErrorTranslator): string | undefined {
  const { invalid, duplicateKeys } = parseNodeLabelPicks(value);
  if (invalid.length > 0) return tNodes("labels.invalidFormat", { items: invalid.join(tNodes("labels.invalidSeparator")) });
  if (duplicateKeys.length > 0) return tNodes("labels.duplicate");
  return undefined;
}
