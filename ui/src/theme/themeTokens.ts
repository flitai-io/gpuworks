import palette from "./palette.json";
import { zeronTokens } from "./zeron.generated";

const { gray, chart, themeColors } = palette;

/**
 * The value of every theme variable, for what cannot read CSS (charts and
 * terminals): Zeron's, with the console's own over them. Neither uses the
 * colours a theme colour changes, so these are the default's.
 */
export const themeTokens = {
  light: { ...zeronTokens.light, ...gray.light, ...chart.light, ...themeColors.sky.light },
  dark: { ...zeronTokens.dark, ...gray.dark, ...chart.dark, ...themeColors.sky.dark },
};
