import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { appsHarness } from "./helpers/appsHarness.tsx";
import { catalogEntry, instance, list } from "./helpers/appFixtures.ts";

// A starting instance says what its node is doing and, while the node waits
// for the health path, what the probe saw with the server's hint; an
// APP_UNHEALTHY failure keeps what the probe saw last; the drawer's Logs tab
// streams the instance's container logs, and says there are none when the
// server answers that the container does not exist.

const closeChannels = trackMessageChannels();
const { a, c, rtl, mount } = await appsHarness();
const { cleanup, screen, within, waitFor } = rtl;
const { appsApi } = await import("../src/appsApi.ts");
type AppInstanceDetail = import("../src/appsApi.ts").AppInstanceDetail;

const original = { ...appsApi };
const originalFetch = globalThis.fetch;
afterEach(() => { cleanup(); Object.assign(appsApi, original); globalThis.fetch = originalFetch; });
after(() => closeChannels());

const fill = (text: string, values: Record<string, unknown>) => Object.entries(values).reduce((s, [k, v]) => s.replaceAll(`{{${k}}}`, String(v)), text);

function serve(...items: AppInstanceDetail[]) {
  appsApi.catalog = async () => list([catalogEntry()]);
  appsApi.instances = async () => list(items);
  appsApi.instance = async (id) => items.find((item) => item.id === id) ?? items[0];
}

test("a starting instance shows its step in the list and, in its details, the probe and the server's hint", async () => {
  serve(
    instance({ id: "i-create", name: "creating", state: "starting", step: "creating_container" }),
    instance({
      id: "i-wait", name: "waiting", state: "starting", step: "awaiting_health",
      probe: { port: 28200, path: "/healthz", status: 401, error: "", hint: "identity" },
    }),
  );
  mount("/apps?tab=instances");
  const row = (name: string) => screen.getByRole("button", { name: fill(a.instances.openDetails, { name }) }).closest("tr") as HTMLElement;
  await screen.findByRole("button", { name: fill(a.instances.openDetails, { name: "waiting" }) });
  assert.ok(within(row("creating")).getByText(a.step.creating_container));
  assert.ok(within(row("waiting")).getByText(a.step.awaiting_health));
  cleanup();
  mount("/apps?tab=instances&instance=i-wait");
  const drawer = await screen.findByRole("dialog", { name: /waiting/ });
  await within(drawer).findByText(a.step.awaiting_health);
  assert.ok(within(drawer).getByText(fill(a.probe.target, { path: "/healthz", port: 28200 })));
  assert.ok(within(drawer).getByText(fill(a.probe.status, { status: 401 })));
  assert.ok(within(drawer).getByText(a.probe.hint.identity));
});

test("an unhealthy failure keeps what the probe saw last: a refused connection and its hint", async () => {
  serve(instance({
    id: "i-bad", name: "bad", state: "failed", code: "APP_UNHEALTHY", message: "the app did not answer /healthz on port 28200 within 10m0s (last: connection refused)",
    probe: { port: 28200, path: "", status: 0, error: "connection_refused", hint: "listen" },
  }));
  mount("/apps?tab=instances&instance=i-bad");
  const drawer = await screen.findByRole("dialog", { name: /bad/ });
  await within(drawer).findByText(c.apiError.APP_UNHEALTHY);
  assert.ok(within(drawer).getByText(fill(a.probe.targetPort, { port: 28200 })));
  assert.ok(within(drawer).getByText(a.probe.error.connection_refused));
  assert.ok(within(drawer).getByText(a.probe.hint.listen));
  assert.ok(within(drawer).getByText("APP_UNHEALTHY"));
});

function logsAnswer(status: number, body: string, code = "") {
  const seen: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    seen.push(String(input));
    if (status !== 200) return new Response(JSON.stringify({ code, params: { id: "i-bad" }, error: "x" }), { status, headers: { "Content-Type": "application/json" } });
    return new Response(body, { status: 200, headers: { "Content-Type": "text/event-stream" } });
  }) as typeof fetch;
  return seen;
}

test("the Logs tab streams the instance's container logs; no container is no logs, not a failure", async () => {
  serve(instance({ id: "i-bad", name: "bad", state: "failed", code: "APP_UNHEALTHY", actions: ["start", "restart", "delete"] }));
  let seen = logsAnswer(200, "data: listening on :8080\n\ndata: health check answered 401\n\n");
  const user = mount("/apps?tab=instances&instance=i-bad");
  const drawer = await screen.findByRole("dialog", { name: /bad/ });
  await user.click(await within(drawer).findByRole("tab", { name: a.logs.title }));
  const lines = await within(drawer).findByLabelText(/Log lines/);
  await waitFor(() => assert.equal(lines.textContent, "listening on :8080\nhealth check answered 401"));
  assert.deepEqual(seen, ["/api/v1/app-instances/i-bad/logs"]);
  cleanup();
  seen = logsAnswer(404, "", "APP_INSTANCE_LOGS_NONE");
  mount("/apps?tab=instances&instance=i-bad&view=logs");
  const again = await screen.findByRole("dialog", { name: /bad/ });
  assert.ok(await within(again).findByText(a.logs.gone));
  assert.equal(within(again).queryByRole("alert"), null);
  assert.deepEqual(seen, ["/api/v1/app-instances/i-bad/logs"]);
});

test("an instance that runs no container has no Logs tab", async () => {
  serve(instance({ id: "i-jobs", name: "tools", state: "jobs_only", actions: ["delete", "run_jobs"] }));
  mount("/apps?tab=instances&instance=i-jobs");
  const drawer = await screen.findByRole("dialog", { name: /tools/ });
  await within(drawer).findAllByRole("tab");
  assert.equal(within(drawer).queryByRole("tab", { name: a.logs.title }), null);
});
