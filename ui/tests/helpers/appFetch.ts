// A fetch double for the app center's wire: every request is recorded with its
// method, path and body, answered by the route that matches it exactly, and
// any other request is a test failure (answered 599 and listed in unexpected).
export interface Seen { method: string; path: string; body: unknown }
export interface Reply { status: number; body?: unknown }

export function fetchServer(routes: Record<string, (seen: Seen) => Reply>) {
  const seen: Seen[] = [];
  const unexpected: string[] = [];
  const original = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const method = init?.method ?? "GET";
    const path = String(input);
    const body = typeof init?.body === "string" ? JSON.parse(init.body) : undefined;
    const entry = { method, path, body };
    seen.push(entry);
    const route = routes[`${method} ${path}`];
    if (!route) {
      unexpected.push(`${method} ${path}`);
      return new Response(JSON.stringify({ error: "unexpected request", code: "INTERNAL_ERROR" }), { status: 599, headers: { "Content-Type": "application/json" } });
    }
    const reply = route(entry);
    if (reply.body === undefined) return new Response(null, { status: reply.status });
    return new Response(JSON.stringify(reply.body), { status: reply.status, headers: { "Content-Type": "application/json" } });
  }) as typeof fetch;
  return { seen, unexpected, restore: () => { globalThis.fetch = original; } };
}

export const ok = (body: unknown): Reply => ({ status: 200, body });
