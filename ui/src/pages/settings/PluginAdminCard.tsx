import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useViewerIsAdmin } from "../../extensions/shell";
import { matchPluginAdminRoute, type PluginAdminRoute } from "./pluginAdminRoute";

type Plugin = { id: string; version: string; admin_iframe?: { routes: PluginAdminRoute[] } };

const ID = /^[a-z][a-z0-9_]{1,31}$/;
const CSP = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'";

export default function PluginAdminCard() {
  const { t } = useTranslation("settings");
  const isAdmin = useViewerIsAdmin();
  const [plugins, setPlugins] = useState<Plugin[]>([]);
  const [selected, setSelected] = useState("");
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    if (!isAdmin) return;
    const load = new AbortController();
    void fetch("/api/v1/plugins", { signal: load.signal, credentials: "same-origin" })
      .then((r) => {
        if (!r.ok) throw Error(String(r.status));
        return r.json() as Promise<{ items: Plugin[] }>;
      })
      .then((r) => setPlugins(r.items.filter((p) => p.admin_iframe && ID.test(p.id))))
      .catch(() => { if (!load.signal.aborted) setFailed(true); });
    return () => load.abort();
  }, [isAdmin]);
  const plugin = plugins.find((p) => p.id === selected);
  if (!isAdmin || (!failed && plugins.length === 0)) return null;
  return (
    <section id="plugin-admin" aria-label={t("pluginAdmin.title")}>
      <label>
        {t("pluginAdmin.title")}{" "}
        <select value={selected} onChange={(e) => setSelected(e.target.value)}>
          <option value="">{t("pluginAdmin.select")}</option>
          {plugins.map((p) => <option key={p.id} value={p.id}>{p.id}</option>)}
        </select>
      </label>
      {failed && <p role="alert">{t("pluginAdmin.failed")}</p>}
      {plugin && <PluginFrame key={plugin.id + "@" + plugin.version} plugin={plugin} />}
    </section>
  );
}

function PluginFrame({ plugin }: { plugin: Plugin }) {
  const { t } = useTranslation("settings");
  const [portal, setPortal] = useState("");
  const [html, setHTML] = useState("");
  const [failed, setFailed] = useState(false);
  const frame = useRef<HTMLIFrameElement>(null);
  const connection = useRef<{ port: MessagePort; abort: AbortController }>(null);
  const base = "/api/v1/x/" + plugin.id;
  useEffect(() => {
    const load = new AbortController();
    void fetch(base + "/ui", { credentials: "same-origin", redirect: "error", signal: load.signal })
      .then((r) => {
        if (!r.ok || !r.headers.get("Content-Type")?.startsWith("text/html")) throw Error(String(r.status));
        return r.text();
      })
      .then((body) => setHTML('<!doctype html><meta http-equiv="Content-Security-Policy" content="' + CSP + '">' + body))
      .catch(() => { if (!load.signal.aborted) setFailed(true); });
    if (plugin.admin_iframe?.routes.some((route) => route.path === "/portal" && route.method === "GET")) {
      void fetch(base + "/portal", { credentials: "same-origin", redirect: "error", signal: load.signal })
        .then((r) => r.ok ? r.json() as Promise<{ url: string }> : null)
        .then((data) => {
          if (!data?.url) return;
          const link = new URL(data.url);
          if ((link.protocol === "http:" || link.protocol === "https:") && link.origin === data.url) {
            setPortal(link.href);
          }
        })
        .catch(() => {});
    }
    return () => {
      load.abort();
      connection.current?.abort.abort();
      connection.current?.port.close();
      connection.current = null;
    };
  }, [base, plugin]);

  const connect = () => {
    const child = frame.current?.contentWindow;
    if (!child) return;
    if (connection.current) {
      // A frame navigation ends its privileges. Only the srcdoc's initial
      // load receives the port.
      connection.current.abort.abort();
      connection.current.port.close();
      return;
    }
    const channel = new MessageChannel();
    const abort = new AbortController();
    connection.current = { port: channel.port1, abort };
    const routes = plugin.admin_iframe?.routes ?? [];
    let pending = 0;
    channel.port1.onmessage = (event: MessageEvent<unknown>) => {
      if (!event.data || typeof event.data !== "object") return;
      const q = event.data as Record<string, unknown>;
      if (typeof q.id !== "string" || q.id.length === 0 || q.id.length > 64) return;
      const id = q.id;
      const route = matchPluginAdminRoute(routes, q);
      if (typeof route === "number") {
        channel.port1.postMessage({ id, status: route });
        return;
      }
      if (pending >= 4) {
        channel.port1.postMessage({ id, status: 429 });
        return;
      }
      let body: string | undefined;
      try {
        body = route.method === "GET" || q.body === undefined ? undefined : JSON.stringify(q.body);
      } catch {
        channel.port1.postMessage({ id, status: 400 });
        return;
      }
      if (body !== undefined && new TextEncoder().encode(body).length > 1024 * 1024) {
        channel.port1.postMessage({ id, status: 413 });
        return;
      }
      pending++;
      void fetch(base + route.path, {
        method: route.method, credentials: "same-origin", redirect: "error", signal: abort.signal,
        headers: { "Content-Type": "application/json" }, body,
      }).then(async (r) => {
        channel.port1.postMessage({ id, status: r.status, body: await r.text() });
      }).catch(() => {
        channel.port1.postMessage({ id, status: 503 });
      }).finally(() => { pending--; });
    };
    child.postMessage({ type: "gpuworks:plugin-connect", protocol: "gwx/1" }, "*", [channel.port2]);
  };
  if (failed) return <p role="alert">{t("pluginAdmin.failed")}</p>;
  if (!html) return <p role="status">{t("pluginAdmin.loading")}</p>;
  return <>
    {portal && <a href={portal} target="_blank" rel="noopener noreferrer">{t("pluginAdmin.portal")}</a>}
    <iframe ref={frame} onLoad={connect} sandbox="allow-scripts" referrerPolicy="no-referrer"
    title={plugin.id} srcDoc={html} style={{ width: "100%", height: "75vh", border: 0 }} />
  </>;
}
