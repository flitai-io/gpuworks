import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { buildQuery, rawRequest, request, StudioApiError } from "../src/api/client";
import { server } from "./server";

describe("api client", () => {
  it("builds query strings: arrays as CSV, booleans as 1/0, empty values dropped", () => {
    expect(buildQuery({ status: ["queued", "running"], only_wrong: true, q: "", page: 2, x: undefined })).toBe(
      "?status=queued%2Crunning&only_wrong=1&page=2",
    );
    expect(buildQuery({})).toBe("");
  });

  it("sends X-Studio-Client and JSON content type on writes, not on reads", async () => {
    const seen: Headers[] = [];
    server.use(
      http.all("*/api/v1/studio/echo", ({ request: r }) => {
        seen.push(r.headers);
        return HttpResponse.json({ ok: true });
      }),
    );
    await request("GET", "/echo");
    await request("POST", "/echo", { a: 1 });
    expect(seen[0].get("X-Studio-Client")).toBeNull();
    expect(seen[1].get("X-Studio-Client")).toBe("1");
    expect(seen[1].get("Content-Type")).toBe("application/json");
  });

  it("the mock rejects writes without the header like the real backend", async () => {
    const res = await fetch(new URL("/api/v1/studio/compile", window.location.href), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ spec: {} }),
    });
    expect(res.status).toBe(403);
    expect(await res.json()).toEqual({
      error: {
        code: "studio.client_header_required",
        message: "missing X-Studio-Client header",
        params: {},
        details: [],
      },
    });
  });

  it("parses the studio error envelope", async () => {
    server.use(
      http.get("*/api/v1/studio/boom", () =>
        HttpResponse.json(
          {
            error: {
              code: "studio.not_found",
              message: "Task x not found",
              params: { kind: "task", id: "x" },
              details: [{ path: "a", message: "b", file: null, line: null }],
            },
          },
          { status: 404 },
        ),
      ),
    );
    const err = (await request("GET", "/boom").catch((e) => e)) as StudioApiError;
    expect(err).toBeInstanceOf(StudioApiError);
    expect(err).toMatchObject({ code: "studio.not_found", status: 404, params: { kind: "task", id: "x" } });
    expect(err.details).toHaveLength(1);
  });

  it("maps the patch error shape and unreadable bodies", async () => {
    server.use(
      http.post("*/api/v1/datasets/custom", () =>
        HttpResponse.json(
          { error: "validation failed", errors: [{ file: "a.jsonl", line: 3, message: "bad" }] },
          { status: 400 },
        ),
      ),
      http.get("*/api/v1/studio/html", () => new HttpResponse("<html>", { status: 502 })),
      http.get("*/api/v1/studio/empty", () => new HttpResponse(null, { status: 204 })),
    );
    const legacy = (await rawRequest("POST", "/api/v1/datasets/custom", {}).catch((e) => e)) as StudioApiError;
    expect(legacy).toMatchObject({ code: "studio.legacy_error", status: 400, message: "validation failed" });
    expect(legacy.details[0]).toMatchObject({ line: 3 });
    const bad = (await request("GET", "/html").catch((e) => e)) as StudioApiError;
    expect(bad).toMatchObject({ code: "studio.bad_response", status: 502 });
    expect(await request("GET", "/empty")).toBeUndefined();
  });

  it("reports network failures as studio.network", async () => {
    server.use(http.get("*/api/v1/studio/down", () => HttpResponse.error()));
    const err = (await request("GET", "/down").catch((e) => e)) as StudioApiError;
    expect(err).toMatchObject({ code: "studio.network", status: 0 });
  });
});
