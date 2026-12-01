// API calls, downloads and report links when the page carries a base path: the
// module reads the meta tag once, so each case loads fresh modules after setting it.
import { http, HttpResponse } from "msw";
import { vi } from "vitest";
import { server } from "./server";

const BASE = "/app/evalscope";

describe("studio below a base path", () => {
  beforeEach(() => {
    const meta = document.createElement("meta");
    meta.id = "base-path-meta";
    meta.setAttribute("name", "evalscope-base-path");
    meta.setAttribute("content", BASE);
    document.head.appendChild(meta);
    vi.resetModules();
  });
  afterEach(() => {
    document.getElementById("base-path-meta")?.remove();
    vi.resetModules();
  });

  it("sends studio and patch API requests below the base", async () => {
    const seen: string[] = [];
    server.use(
      http.get(`*${BASE}/api/v1/studio/info`, ({ request }) => {
        seen.push(new URL(request.url).pathname);
        return HttpResponse.json({ ok: true });
      }),
      http.get(`*${BASE}/api/v1/datasets/custom`, ({ request }) => {
        seen.push(new URL(request.url).pathname);
        return HttpResponse.json({ root: "/data", types: [], datasets: [] });
      }),
    );
    const client = await import("../src/api/client");
    await client.request("GET", "/info");
    await client.rawRequest("GET", "/api/v1/datasets/custom");
    expect(seen).toEqual([`${BASE}/api/v1/studio/info`, `${BASE}/api/v1/datasets/custom`]);
  });

  it("builds download and report links below the base", async () => {
    const client = await import("../src/api/client");
    expect(client.studioUrl("/tasks/t1/export.csv")).toBe(`${BASE}/api/v1/studio/tasks/t1/export.csv`);
    const tasks = await import("../src/api/endpoints/tasks");
    expect(tasks.compareExportUrl(["a", "b"])).toBe(`${BASE}/api/v1/studio/compare/export.csv?tasks=a%2Cb`);
    const { reportUrl } = await import("../src/pages/tasks/taskActions");
    expect(reportUrl("t1", "/o")).toBe(`${BASE}/api/v1/reports/runs/t1/html?root_path=%2Fo`);
  });
});
