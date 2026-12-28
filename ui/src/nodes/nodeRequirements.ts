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
    if (typeof item !== "string") {
      invalid.push(String(item));
      continue;
    }
    const raw = item.trim();
    if (!raw) {
      invalid.push(item);
      continue;
    }
    const split = raw.indexOf("=");
    if (split <= 0) {
      invalid.push(raw);
      continue;
    }
    const key = raw.slice(0, split).trim();
    const value = raw.slice(split + 1).trim();
    if (!key || (isReservedSystemKey(key) && !value)) {
      invalid.push(raw);
      continue;
    }
    const existing = byKey.get(key) ?? [];
    if (!existing.includes(value)) byKey.set(key, [...existing, value]);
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
