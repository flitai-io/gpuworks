import type { EChartsOption } from "echarts";
import type { ColorMode } from "./colorMode";
import { colors, mix } from "./tokens";
import { themeTokens } from "./themeTokens";

// ECharts paints on a canvas, which knows neither CSS variables nor
// color-mix(). Chart options are written with the same `colors` as the rest of
// the console and resolved here, for the theme shown, just before setOption.

type RGBA = [number, number, number, number];

function parse(color: string): RGBA {
  const hex = color.match(/^#([0-9a-f]{6})([0-9a-f]{2})?$/i);
  if (hex) {
    const n = Number.parseInt(hex[1], 16);
    return [n >> 16, (n >> 8) & 255, n & 255, hex[2] ? Number.parseInt(hex[2], 16) / 255 : 1];
  }
  if (color === "transparent") return [0, 0, 0, 0];
  const rgb = color.match(/^rgba?\(([\d.]+)[ ,]+([\d.]+)[ ,]+([\d.]+)(?:[ ,/]+([\d.]+))?\)$/);
  if (!rgb) throw new Error(`Not a colour a chart can draw: ${color}`);
  return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3]), rgb[4] === undefined ? 1 : Number(rgb[4])];
}

function format([r, g, b, a]: RGBA): string {
  const channels = [r, g, b].map(Math.round);
  return a >= 1 ? `#${channels.map((v) => v.toString(16).padStart(2, "0")).join("")}` : `rgba(${channels.join(", ")}, ${+a.toFixed(3)})`;
}

/** resolveColor is the value a colour from theme/tokens.ts has in a theme. */
export function resolveColor(value: string, mode: ColorMode): string {
  const plain = value.replace(/var\(--([\w-]+)\)/g, (whole, name: string) => (themeTokens[mode] as Record<string, string>)[name] ?? whole);
  const mixed = plain.match(/^color-mix\(in srgb, (.+) ([\d.]+)%, (.+)\)$/);
  if (!mixed) return format(parse(plain));
  const [a, b, share] = [parse(mixed[1]), parse(mixed[3]), Number(mixed[2]) / 100];
  const alpha = a[3] * share + b[3] * (1 - share);
  // CSS mixes premultiplied values, so transparent does not darken the colour.
  const channel = (i: number) => alpha ? (a[i] * a[3] * share + b[i] * b[3] * (1 - share)) / alpha : 0;
  return format([channel(0), channel(1), channel(2), alpha]);
}

const themed = (value: string) => value.startsWith("var(--") || value.startsWith("color-mix(");

// Series names and axis labels can also contain CSS-looking text.
function resolveAll(value: unknown, mode: ColorMode, property = ""): unknown {
  if (typeof value === "string") return /(?:^color$|Color$|^fill$|^stroke$)/.test(property) && themed(value) ? resolveColor(value, mode) : value;
  if (Array.isArray(value)) {
    // Data points hold no colours; there can be thousands of them.
    const first: unknown = Array.isArray(value[0]) ? value[0][0] : value[0];
    return typeof first === "number" ? value : value.map((entry) => resolveAll(entry, mode, property));
  }
  if (value && Object.getPrototypeOf(value) === Object.prototype) {
    return Object.fromEntries(Object.entries(value).map(([key, entry]) => [key, resolveAll(entry, mode, key)]));
  }
  return value;
}

type Part = Record<string, unknown>;
/** Fills in what an option leaves to ECharts, whose defaults are meant for a white page. */
function withDefaults(part: unknown, defaults: Part): unknown {
  if (Array.isArray(part)) return part.map((entry) => withDefaults(entry, defaults));
  if (!part || Object.getPrototypeOf(part) !== Object.prototype) return part;
  const merged = { ...defaults, ...(part as Part) };
  // Recurse only into style objects we supply, never into the chart data.
  for (const [key, value] of Object.entries(defaults)) {
    if (value && typeof value === "object" && Object.hasOwn(part, key)) {
      merged[key] = withDefaults(merged[key], value as Part);
    }
  }
  return merged;
}

function zoomDefaults(zoom: unknown): unknown {
  if (Array.isArray(zoom)) return zoom.map(zoomDefaults);
  if (!zoom || (zoom as Part).type === "inside") return zoom;
  return withDefaults(zoom, {
    textStyle: { color: colors.chartTick },
    borderColor: colors.controlBorder,
    fillerColor: mix(colors.chartPrimary, 15, "transparent"),
    dataBackground: { lineStyle: { color: colors.chartTick }, areaStyle: { color: colors.chartTick } },
    selectedDataBackground: { lineStyle: { color: colors.chartPrimary }, areaStyle: { color: colors.chartPrimary } },
    handleStyle: { color: colors.white, borderColor: colors.chartTick },
    moveHandleStyle: { color: colors.chartTick },
    brushStyle: { color: colors.chartPrimary },
    emphasis: { handleStyle: { borderColor: colors.chartPrimary } },
  });
}

/** chartOption is the option as ECharts takes it, in the colours of the theme shown. */
export function chartOption(option: EChartsOption, mode: ColorMode): EChartsOption {
  const axis = { axisLabel: { color: colors.chartTick }, nameTextStyle: { color: colors.chartTick } };
  // The default symbol of a line is a ring filled with white.
  const dots = (series: unknown): unknown => Array.isArray(series) ? series.map(dots)
    : (series as Part | undefined)?.type === "line" ? { symbol: mode === "dark" ? "circle" : "emptyCircle", ...(series as Part) } : series;
  const parts: Part = {
    ...option,
    tooltip: withDefaults(option.tooltip, { backgroundColor: "var(--surface-popup)", borderColor: colors.border, textStyle: { color: colors.ink } }),
    legend: withDefaults(option.legend, { textStyle: { color: colors.ink }, inactiveColor: colors.chartTick, pageIconColor: colors.text, pageIconInactiveColor: colors.controlBorder, pageTextStyle: { color: colors.text } }),
    xAxis: withDefaults(option.xAxis, axis),
    yAxis: withDefaults(option.yAxis, axis),
    dataZoom: zoomDefaults(option.dataZoom),
    series: dots(option.series),
  };
  for (const key of ["tooltip", "legend", "xAxis", "yAxis", "dataZoom", "series"]) if (parts[key] === undefined) delete parts[key];
  return resolveAll(parts, mode) as EChartsOption;
}
