import { render, screen } from "@testing-library/react";
import userEvent, { PointerEventsCheckLevel } from "@testing-library/user-event";
import { http, HttpResponse, delay } from "msw";
import { createMemoryRouter, RouterProvider } from "react-router-dom";
import { AppProviders, makeQueryClient } from "../src/App";
import { ROUTER_FUTURE, routes } from "../src/routes";
import { server } from "./server";

export function renderRoute(path: string) {
  const router = createMemoryRouter(routes, { initialEntries: [path], future: ROUTER_FUTURE });
  const client = makeQueryClient();
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retry: false } });
  // pointerEventsCheck walks getComputedStyle up the tree on every event (slow with antd CSS-in-JS).
  const user = userEvent.setup({ pointerEventsCheck: PointerEventsCheckLevel.Never });
  const utils = render(
    <AppProviders client={client}>
      <RouterProvider router={router} future={{ v7_startTransition: true }} />
    </AppProviders>,
  );
  return { ...utils, router, client, user };
}

/** Make one studio route answer with an error envelope. */
export function failRoute(
  method: "get" | "post" | "put" | "delete",
  path: string,
  status: number,
  code: string,
  params: Record<string, unknown> = {},
  message = "boom",
) {
  server.use(
    http[method](`*/api/v1/studio${path}`, () =>
      HttpResponse.json({ error: { code, message, params, details: [] } }, { status }),
    ),
  );
}

/** Keep one route pending forever (loading state). */
export function hangRoute(method: "get" | "post", path: string) {
  server.use(
    http[method](`*/api/v1/studio${path}`, async () => {
      await delay("infinite");
      return HttpResponse.json({});
    }),
  );
}

/** Replace a GET route's JSON body. */
export function stubGet(path: string, body: Record<string, unknown> | unknown[]) {
  server.use(http.get(`*/api/v1/studio${path}`, () => HttpResponse.json(body as Record<string, unknown>)));
}

/** Record the JSON bodies posted to a route while still letting the mock answer. */
export function spyRequests(method: "post" | "put" | "delete", path: string) {
  const calls: { body: unknown; headers: Headers; url: string }[] = [];
  server.events.on("request:start", async ({ request }) => {
    const url = new URL(request.url);
    if (request.method.toLowerCase() !== method) return;
    if (!matchPath(url.pathname, `/api/v1/studio${path}`)) return;
    const text = await request.clone().text();
    let body: unknown = text;
    try {
      body = text ? JSON.parse(text) : undefined;
    } catch {
      /* multipart */
    }
    calls.push({ body, headers: request.headers, url: request.url });
  });
  return calls;
}

function matchPath(actual: string, pattern: string): boolean {
  const re = new RegExp(`^${pattern.replace(/:[a-z_]+/gi, "[^/]+")}$`);
  return re.test(actual);
}

export const findLoading = () => screen.findByRole("status", { name: "加载中" });
