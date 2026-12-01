/// <reference types="vitest" />
import { createReadStream } from "node:fs";
import { createRequire } from "node:module";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";

const require = createRequire(import.meta.url);

// In mock mode the MSW service worker is served straight from node_modules so
// no generated worker file is committed or shipped in the production bundle.
function mswWorker(): Plugin {
  return {
    name: "studio-msw-worker",
    apply: "serve",
    configureServer(server) {
      const workerPath = require.resolve("msw/mockServiceWorker.js");
      server.middlewares.use("/studio/mockServiceWorker.js", (_req, res) => {
        res.setHeader("Content-Type", "application/javascript");
        res.setHeader("Service-Worker-Allowed", "/");
        createReadStream(workerPath).pipe(res);
      });
    },
  };
}

export default defineConfig(({ command, mode }) => ({
  // The build uses relative URLs: the service serves the studio at <base>/studio/
  // and rewrites index.html's "./" references to that path (any base path, see
  // studio_service/evalscope_studio/ui.py); chunks import each other relative to
  // their own URL. The dev server keeps /studio/.
  base: command === "build" ? "./" : "/studio/",
  plugins: [react(), ...(mode === "mock" ? [mswWorker()] : [])],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    chunkSizeWarningLimit: 1500,
    rollupOptions: {
      output: {
        manualChunks: {
          react: ["react", "react-dom", "react-router-dom", "@tanstack/react-query"],
          antd: ["antd", "@ant-design/icons"],
          codemirror: [
            "@uiw/react-codemirror",
            "@codemirror/lang-python",
            "@codemirror/lang-yaml",
            "@codemirror/lang-json",
          ],
        },
      },
    },
  },
  server: {
    port: Number(process.env.STUDIO_DEV_PORT ?? 5174),
    proxy:
      mode === "mock"
        ? undefined
        : {
            // Real backend: `evalscope-studio serve` (default :9000). Override with STUDIO_BACKEND.
            "/api": { target: process.env.STUDIO_BACKEND ?? "http://127.0.0.1:9000", changeOrigin: true },
            "/dashboard": { target: process.env.STUDIO_BACKEND ?? "http://127.0.0.1:9000", changeOrigin: true },
          },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./tests/setup.ts"],
    include: ["tests/**/*.test.{ts,tsx}"],
    testTimeout: 60000,
    css: false,
    coverage: {
      provider: "v8",
      all: true,
      include: ["src/**/*.{ts,tsx}"],
      exclude: ["src/**/*.d.ts", "src/mocks/browser.ts", "src/main.tsx"],
      reporter: ["text-summary", "lcov"],
    },
  },
}));
