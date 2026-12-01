import dayjs from "dayjs";
import relativeTime from "dayjs/plugin/relativeTime";
import utc from "dayjs/plugin/utc";
import timezone from "dayjs/plugin/timezone";
import "dayjs/locale/zh-cn";
import "dayjs/locale/en";
import type { MetricSemantics } from "../api/types";
import { currentLocale } from "./locale";

dayjs.extend(relativeTime);
dayjs.extend(utc);
dayjs.extend(timezone);

export function formatTime(iso: string | null | undefined): string {
  if (!iso) return "—";
  const d = dayjs(iso);
  return d.isValid() ? d.format("YYYY-MM-DD HH:mm:ss") : iso;
}

export function formatRelative(iso: string | null | undefined, now?: Date): string {
  if (!iso) return "—";
  const d = dayjs(iso);
  if (!d.isValid()) return iso;
  const loc = currentLocale() === "zh" ? "zh-cn" : "en";
  return d.locale(loc).from(now ? dayjs(now) : dayjs());
}

export function formatDuration(seconds: number | null | undefined): string {
  if (seconds == null || !Number.isFinite(seconds)) return "—";
  const s = Math.max(0, Math.round(seconds));
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  if (h) return `${h}h${m.toString().padStart(2, "0")}m`;
  if (m) return `${m}m${sec.toString().padStart(2, "0")}s`;
  return `${sec}s`;
}

/** Display a 0–1 score using the report semantics when known, else as percent. */
/** A per-sample score as a number: pass/fail metrics may arrive as booleans, unknown shapes as null. */
export function scoreNumber(v: unknown): number | null {
  if (typeof v === "boolean") return v ? 1 : 0;
  if (typeof v === "number") return Number.isFinite(v) ? v : null;
  if (typeof v === "string" && v.trim() !== "" && Number.isFinite(Number(v))) return Number(v);
  return null;
}

export function formatScore(
  score: number | null | undefined,
  semantics?: Pick<MetricSemantics, "display_multiplier" | "display_unit" | "display_precision"> | null,
  displayKind?: string,
): string {
  if (score == null || !Number.isFinite(score)) return "—";
  if (semantics) {
    const v = score * (semantics.display_multiplier ?? 1);
    return `${v.toFixed(semantics.display_precision ?? 1)}${semantics.display_unit ?? ""}`;
  }
  if (displayKind && displayKind !== "percent") return score.toFixed(3);
  return `${(score * 100).toFixed(1)}%`;
}

/** Signed delta in percentage points (e.g. +3.1). */
export function formatDelta(delta: number | null | undefined): string {
  if (delta == null || !Number.isFinite(delta)) return "";
  const pts = delta * 100;
  const s = pts.toFixed(1);
  return pts > 0 ? `+${s}` : s;
}

export function formatBytes(n: number | null | undefined): string {
  if (n == null) return "—";
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let v = n;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(1)} ${units[i]}`;
}

export function truncate(s: string | null | undefined, n: number): string {
  if (!s) return "";
  return s.length > n ? `${s.slice(0, n)}…` : s;
}
