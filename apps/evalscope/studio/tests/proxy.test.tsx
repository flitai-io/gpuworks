import { screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { failRoute, renderRoute, spyRequests } from "./utils";
import { toProxyInput } from "../src/pages/endpoints/proxyForm";
import { maskProxyUrl, mockRoute } from "../src/mocks/logic/proxy";

type User = ReturnType<typeof renderRoute>["user"];

const DEEPSEEK = "ep_9d3f0w2k5p";
const NODE_ROUTE = "节点代理 http://***:***@proxy.corp.example:3128（HTTPS_PROXY）";

async function fill(user: User, el: HTMLElement, text: string) {
  await user.click(el);
  await user.paste(text);
}

async function drawerTitled(title: string) {
  const el = await screen.findByText(title, { selector: ".ant-drawer-title" });
  return el.closest('[role="dialog"]') as HTMLElement;
}

async function openAdd(user: User) {
  await user.click(await screen.findByRole("button", { name: "添加端点" }));
  const dialog = await drawerTitled("添加端点");
  await fill(user, within(dialog).getByLabelText("名称"), "海外网关");
  await fill(user, within(dialog).getByLabelText("Base URL"), "https://gw.example.com/v1");
  await fill(user, within(dialog).getByLabelText("API Key"), "sk-secret-k3y9");
  return dialog;
}

async function openEdit(user: User, name: string) {
  await user.click(await screen.findByRole("button", { name: `编辑 ${name}` }));
  return await drawerTitled("编辑端点");
}

describe("proxy form helpers", () => {
  it("always sends the mode and sends a URL only when typed in custom mode", () => {
    expect(toProxyInput(undefined)).toEqual({ mode: "node", no_proxy: "" });
    expect(toProxyInput({ mode: "node", url: "http://ignored:1", no_proxy: " .corp " })).toEqual({
      mode: "node",
      no_proxy: ".corp",
    });
    expect(toProxyInput({ mode: "custom", url: "", no_proxy: "" })).toEqual({ mode: "custom", no_proxy: "" });
    expect(toProxyInput({ mode: "custom", url: " http://p:3128 ", no_proxy: "" })).toEqual({
      mode: "custom",
      url: "http://p:3128",
      no_proxy: "",
    });
    expect(toProxyInput({ mode: "direct", no_proxy: "x.org" })).toEqual({ mode: "direct", no_proxy: "" });
  });

  it("mock masking and routes follow the contract", () => {
    expect(maskProxyUrl("http://u:p@h:1")).toBe("http://***:***@h:1");
    expect(maskProxyUrl("http://h:1")).toBe("http://h:1");
    const custom = { mode: "custom" as const, url: "http://h:1", has_credentials: false, no_proxy: "" };
    expect(mockRoute("https://a.example.com/v1", custom).reason).toBe("custom");
    expect(mockRoute("https://a.example.com/v1", { ...custom, no_proxy: ".example.com" }).reason).toBe("no_proxy");
    expect(mockRoute("http://127.0.0.1:8000/v1", { ...custom, mode: "node", url: null }).reason).toBe("no_proxy");
    expect(mockRoute("http://plain/v1", { ...custom, mode: "node", url: null }).reason).toBe("node_unset");
  });
});

describe("Endpoints page: proxy", () => {
  it("shows each endpoint's current route, credentials masked", async () => {
    renderRoute("/endpoints");
    expect(await screen.findByText(NODE_ROUTE)).toBeInTheDocument();
    expect(screen.getByText("指定代理 http://***:***@proxy.corp.example:8080")).toBeInTheDocument();
    expect(screen.getByRole("columnheader", { name: "代理" })).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("ops:pw");
  });

  it("follows the node by default and shows the node's proxy", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    expect(within(dialog).getByRole("radio", { name: "跟随节点" })).toBeChecked();
    expect(
      await within(dialog).findByText(/HTTPS_PROXY=http:\/\/\*\*\*:\*\*\*@proxy\.corp\.example:3128/),
    ).toBeInTheDocument();
    expect(within(dialog).getByText(/NO_PROXY：127\.0\.0\.1,localhost,::1/)).toBeInTheDocument();
    await fill(user, within(dialog).getByLabelText(/^不走代理的地址/), "gw.example.com");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({ mode: "node", no_proxy: "gw.example.com" });
    expect(await screen.findByText("直连（命中 NO_PROXY）")).toBeInTheDocument();
  });

  it("creates an endpoint with a custom proxy and never shows its password again", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("radio", { name: "指定代理" }));
    await fill(user, within(dialog).getByLabelText("代理地址"), "http://alice:s3cret@proxy.example:3128");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({
      mode: "custom",
      url: "http://alice:s3cret@proxy.example:3128",
      no_proxy: "",
    });
    expect(await screen.findByText("指定代理 http://***:***@proxy.example:3128")).toBeInTheDocument();
    expect(document.body.textContent).not.toContain("s3cret");
  });

  it("validates the proxy URL before sending", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("radio", { name: "指定代理" }));
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await within(dialog).findByText("请填写代理地址")).toBeInTheDocument();
    await fill(user, within(dialog).getByLabelText("代理地址"), "ftp://proxy.example/x");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(
      await within(dialog).findByText("需要 http://、https://、socks5:// 或 socks5h:// 开头的地址，不带路径"),
    ).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("selects a mode with the keyboard and hides NO_PROXY for direct", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    const direct = within(dialog).getByRole("radio", { name: "直连" });
    direct.focus();
    await user.keyboard(" ");
    expect(direct).toBeChecked();
    expect(within(dialog).queryByLabelText(/^不走代理的地址/)).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({ mode: "direct", no_proxy: "" });
    expect(await screen.findAllByText("直连")).not.toHaveLength(0);
  });

  it("keeps a saved custom proxy unless replaced", async () => {
    const calls = spyRequests("put", `/endpoints/${DEEPSEEK}`);
    const { user } = renderRoute("/endpoints");
    let dialog = await openEdit(user, "DeepSeek");
    expect(within(dialog).getByRole("radio", { name: "指定代理" })).toBeChecked();
    expect(within(dialog).getByText("已保存 http://***:***@proxy.corp.example:8080")).toBeInTheDocument();
    expect(within(dialog).queryByLabelText("代理地址")).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({ mode: "custom", no_proxy: "" });

    dialog = await openEdit(user, "DeepSeek");
    await user.click(within(dialog).getByRole("button", { name: "更换" }));
    await fill(user, within(dialog).getByLabelText("代理地址"), "https://proxy2.example:8443");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect((calls[1].body as Record<string, unknown>).proxy).toEqual({
      mode: "custom",
      url: "https://proxy2.example:8443",
      no_proxy: "",
    });
    expect(await screen.findByText("指定代理 https://proxy2.example:8443")).toBeInTheDocument();
  });

  it("cancelling a replacement sends no URL", async () => {
    const calls = spyRequests("put", `/endpoints/${DEEPSEEK}`);
    const { user } = renderRoute("/endpoints");
    const dialog = await openEdit(user, "DeepSeek");
    await user.click(within(dialog).getByRole("button", { name: "更换" }));
    await fill(user, within(dialog).getByLabelText("代理地址"), "http://typo");
    await user.click(within(dialog).getByRole("button", { name: "取消更换，保留已保存的代理地址" }));
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({ mode: "custom", no_proxy: "" });
  });

  it("names the route a connection test took", async () => {
    const calls = spyRequests("post", "/endpoints/test");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("radio", { name: "指定代理" }));
    await fill(user, within(dialog).getByLabelText("代理地址"), "http://bob:pw9@proxy.example:3128");
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    const via = await within(dialog).findByRole("group", { name: "经由" });
    expect(within(via).getByText("指定代理 http://***:***@proxy.example:3128")).toBeInTheDocument();
    expect(within(dialog).getByText("312 ms")).toBeInTheDocument();
    expect((calls[0].body as Record<string, unknown>).proxy).toEqual({
      mode: "custom",
      url: "http://bob:pw9@proxy.example:3128",
      no_proxy: "",
    });
  });

  it("the table's quick test shows the saved route", async () => {
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "测试 OpenAI 官方" }));
    const via = await screen.findByRole("group", { name: "经由" });
    expect(within(via).getByText(NODE_ROUTE)).toBeInTheDocument();
  });

  it("shows the server's wording when the image cannot do SOCKS", async () => {
    failRoute("post", "/endpoints", 400, "endpoint.proxy_unsupported", { scheme: "socks5" });
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("radio", { name: "指定代理" }));
    await fill(user, within(dialog).getByLabelText("代理地址"), "socks5://proxy.example:1080");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(
      await within(dialog).findByText("镜像缺少 socks5:// 代理所需的依赖，请改用 http:// 或 https:// 代理"),
    ).toBeInTheDocument();
  });

  it("shows nothing about the node when it has no proxy", async () => {
    const { stubGet } = await import("./utils");
    const { info } = await import("../src/mocks/fixtures");
    stubGet("/info", {
      ...info,
      node_proxy: { http: null, https: null, all: null, no_proxy: "", no_proxy_env_var: null },
    });
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    expect(
      await within(dialog).findByText("节点未配置代理（容器里没有 HTTP(S)_PROXY / ALL_PROXY）。"),
    ).toBeInTheDocument();
  });
});
