import type { Plugin } from "vite";

// The console supports Chrome 121 and Firefox 123 (docs/dev/ui.md); light-dark()
// needs Chrome 123. Zeron's CSS is resolved when it is installed
// (scripts/zeron-registry.sh), but badge-colors.ts builds the value at run time
// and is CLI-owned, so it is rewritten here. Of the two variables one is always
// invalid, which picks its fallback, and the other is empty
// (src/theme/layers.css sets them per theme).
export function lowerLightDark(code: string) {
  return code.replace(/light-dark\((\$\{[^{}]+\}), (\$\{[^{}]+\})\)/g, "var(--when-light, $1) var(--when-dark, $2)");
}

/** Every build of the console and of the component gallery uses this plugin; it
 * fails the build if light-dark() reaches the output in any other form. */
export function browserFloor(): Plugin {
  return {
    name: "gpuworks-browser-floor",
    enforce: "pre",
    transform(code, id) {
      if (!/\/src\/components\/ui\/[^?]+\.tsx?$/.test(id) || !code.includes("light-dark(")) return null;
      return { code: lowerLightDark(code), map: null };
    },
    generateBundle(_options, bundle) {
      for (const file of Object.values(bundle)) {
        const text = file.type === "chunk" ? file.code : typeof file.source === "string" ? file.source : "";
        if (/\.(js|css)$/.test(file.fileName) && text.includes("light-dark(")) this.error(`${file.fileName} uses light-dark(), which Chrome 121 does not support`);
      }
    },
  };
}
