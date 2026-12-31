// Colours for inline styles and SVG, as references to the theme's CSS variables:
// they follow a theme switch without a render. A canvas cannot read them;
// charts go through theme/chartTheme.ts.
export const colors = {
  primary: "var(--brand)",
  primaryHover: "var(--brand-hover)",
  primaryActive: "var(--brand-active)",
  primarySoft: "var(--brand-soft)",
  ink: "var(--fg-default)",
  text: "var(--fg-muted)",
  muted: "var(--fg-subtle)",
  weak: "var(--fg-subtle)",
  border: "var(--border)",
  borderSoft: "var(--border-subtle)",
  track: "var(--neutral-status-surface-raised)",
  neutral: "var(--neutral)",
  controlBorder: "var(--input)",
  canvas: "var(--surface-base)",
  white: "var(--surface-floating)",
  success: "var(--success-strong)",
  successSoft: "var(--success-surface)",
  successText: "var(--fg-success)",
  warning: "var(--warning-strong)",
  warningSoft: "var(--warning-surface-subtle)",
  warningText: "var(--fg-warning)",
  danger: "var(--destructive-action)",
  dangerHover: "var(--destructive-action-hover)",
  dangerSoft: "var(--danger-surface-subtle)",
  dangerText: "var(--fg-danger)",
  chartPrimary: "var(--chart-1)",
  chartSecondary: "var(--chart-2)",
  chartTertiary: "var(--chart-3)",
  chartQuaternary: "var(--chart-4)",
  chartTeal: "var(--chart-5)",
  chartViolet: "var(--chart-6)",
  chartSlate: "var(--chart-7)",
  chartGrid: "var(--border-subtle)",
  chartTick: "var(--fg-subtle)",
} as const;

/** `percent` of color over `base`; theme/chartTheme.ts can resolve it for a canvas. */
export function mix(color: string, percent: number, base: string = colors.white): string {
  return `color-mix(in srgb, ${color} ${Math.min(100, Math.max(0, Math.round(percent)))}%, ${base})`;
}

/**
 * One hue from the page's surface to the strongest contrast with it, for
 * counts and shares: "more" is darker in the light theme, brighter in the dark.
 */
export const sequentialRamp = [
  mix(colors.chartPrimary, 20), mix(colors.chartPrimary, 40), mix(colors.chartPrimary, 65),
  mix(colors.chartPrimary, 85), colors.chartPrimary, mix(colors.chartPrimary, 55, colors.ink),
] as const;
