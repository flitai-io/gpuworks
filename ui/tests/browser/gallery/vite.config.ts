// Builds the component gallery against one source tree. It is a test page and
// never part of the console bundle. GALLERY_SRC names the ui/src to draw the
// components from, so the same samples show an older version of them too.
import { resolve } from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";
import { browserFloor } from "../../../vite-browser-floor";

const src = resolve(process.env.GALLERY_SRC || resolve(__dirname, "../../../src"));

export default defineConfig({
  root: __dirname,
  base: "./",
  publicDir: false,
  resolve: { alias: { "@": src }, dedupe: ["react", "react-dom"] },
  plugins: [browserFloor(), react(), tailwindcss()],
  build: { target: ["chrome121", "firefox123"], outDir: resolve(process.env.GALLERY_OUT || "node_modules/.cache/gallery"), emptyOutDir: true, chunkSizeWarningLimit: 5000 },
});
