import React from "react";
import ReactDOM from "react-dom/client";
import { createBrowserRouter, RouterProvider } from "react-router-dom";
import { AppProviders, makeQueryClient } from "./App";
import { routerBasename } from "./basePath";
import { initI18n } from "./i18n";
import { ROUTER_FUTURE, routes } from "./routes";
import "./styles.css";

async function boot() {
  if (import.meta.env.VITE_STUDIO_MOCK === "1") {
    const { startMockWorker } = await import("./mocks/browser");
    await startMockWorker();
  }
  initI18n();
  const router = createBrowserRouter(routes, { basename: routerBasename(), future: ROUTER_FUTURE });
  const client = makeQueryClient();
  ReactDOM.createRoot(document.getElementById("root")!).render(
    <React.StrictMode>
      <AppProviders client={client}>
        <RouterProvider router={router} future={{ v7_startTransition: true }} />
      </AppProviders>
    </React.StrictMode>,
  );
}

void boot();
