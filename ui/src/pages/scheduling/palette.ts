import { colors } from "../../theme/tokens";

export const schedulingColors = {
  serving: colors.chartPrimary, sleeping: colors.chartTeal, starting: colors.chartSecondary,
  computeContainer: colors.chartTertiary, external: colors.muted, free: colors.successSoft, freeBorder: colors.success,
  failed: colors.danger, offline: colors.track, switching: colors.ink,
};

export function deploymentColor(id: number) {
  return `hsl(${(id * 137.508) % 360} 61% var(--deployment-lightness))`;
}
