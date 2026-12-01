// Dev-only mock backend (`npm run dev:mock`). Never imported by the production
// build: main.tsx loads it behind `import.meta.env.VITE_STUDIO_MOCK`.
import { setupWorker } from "msw/browser";
import { db } from "./db";
import { handlers } from "./handlers";

export async function startMockWorker() {
  db.simulate = true;
  const worker = setupWorker(...handlers);
  await worker.start({
    serviceWorker: { url: "/studio/mockServiceWorker.js", options: { scope: "/studio/" } },
    onUnhandledRequest: "bypass",
    quiet: true,
  });
}
