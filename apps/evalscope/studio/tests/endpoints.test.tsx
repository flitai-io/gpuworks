import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { describe, expect, it } from "vitest";
import { server } from "./server";
import { failRoute, findLoading, hangRoute, renderRoute, spyRequests, stubGet } from "./utils";

type User = ReturnType<typeof renderRoute>["user"];

const OPENAI = "ep_7k2m9q4x1a";
const DEEPSEEK = "ep_9d3f0w2k5p";

/** Focus the field and paste the text: far cheaper than per-key typing on the full app tree. */
async function fill(user: User, el: HTMLElement, text: string) {
  await user.click(el);
  await user.paste(text);
}

/** The endpoint drawer; the app shell also keeps a (closed) navigation drawer in the DOM. */
async function drawerTitled(title: string) {
  const el = await screen.findByText(title, { selector: ".ant-drawer-title" });
  return el.closest('[role="dialog"]') as HTMLElement;
}
const drawerGone = (title: string) =>
  waitFor(() => expect(screen.queryByText(title, { selector: ".ant-drawer-title" })).not.toBeInTheDocument());

async function openAdd(user: User) {
  await user.click(await screen.findByRole("button", { name: "添加端点" }));
  return await drawerTitled("添加端点");
}

async function fillBasics(user: User, dialog: HTMLElement, over: { name?: string; url?: string; key?: string } = {}) {
  await fill(user, within(dialog).getByLabelText("名称"), over.name ?? "自建网关");
  await fill(user, within(dialog).getByLabelText("Base URL"), over.url ?? "https://gw.example.com/v1/");
  if (over.key !== "") await fill(user, within(dialog).getByLabelText("API Key"), over.key ?? "sk-secret-k3y9");
}

describe("EndpointsPage states", () => {
  it("shows a skeleton while loading", async () => {
    hangRoute("get", "/endpoints");
    renderRoute("/endpoints");
    expect(await findLoading()).toBeInTheDocument();
  });

  it("shows the localized error and retries", async () => {
    failRoute("get", "/endpoints", 500, "studio.internal");
    const { user } = renderRoute("/endpoints");
    expect(await screen.findByText("服务端内部错误，请查看服务日志")).toBeInTheDocument();
    server.resetHandlers();
    await user.click(screen.getByRole("button", { name: "重试" }));
    expect(await screen.findByText("OpenAI 官方")).toBeInTheDocument();
  });

  it("guides to the first endpoint when there is none", async () => {
    stubGet("/endpoints", { items: [] });
    const { user } = renderRoute("/endpoints");
    expect(await screen.findByText("还没有外部端点")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "添加第一个端点" }));
    expect(await drawerTitled("添加端点")).toBeInTheDocument();
  });

  it("lists platform models and external endpoints", async () => {
    renderRoute("/endpoints");
    expect(await screen.findByText(/不发到浏览器/)).toBeInTheDocument();
    const platform = await screen.findByRole("list", { name: "平台模型列表" });
    expect(within(platform).getByText("Qwen/Qwen3-0.6B-3a8f")).toBeInTheDocument();
    const row = (await screen.findByText("OpenAI 官方")).closest("tr") as HTMLElement;
    expect(within(row).getByText("https://api.openai.com/v1")).toBeInTheDocument();
    expect(within(row).getByText("保存 key")).toBeInTheDocument();
    expect(within(row).getByText("••••x9Qa")).toBeInTheDocument();
    expect(within(row).getByText("2 个模型")).toBeInTheDocument();
    expect(within(row).getByText("60 秒")).toBeInTheDocument();
    const deepseek = screen.getByText("DeepSeek").closest("tr") as HTMLElement;
    expect(within(deepseek).getByText("每次运行时输入")).toBeInTheDocument();
    expect(within(deepseek).getByText("尚未拉取")).toBeInTheDocument();
  });

  it("explains a missing platform group", async () => {
    stubGet("/models", { groups: [], fetched_at: "2026-10-21T15:30:12+08:00" });
    renderRoute("/endpoints");
    expect(await screen.findByText(/未配置平台默认地址/)).toBeInTheDocument();
  });
});

describe("EndpointDrawer: create", () => {
  it("posts the literal body with the client header and refreshes the list", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "添加请求头" }));
    await fill(user, within(dialog).getByLabelText("请求头 1 名称"), "OpenAI-Organization");
    await fill(user, within(dialog).getByLabelText("请求头 1 的值"), "org-1");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));

    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toEqual({
      name: "自建网关",
      base_url: "https://gw.example.com/v1/",
      key_mode: "saved",
      api_key: "sk-secret-k3y9",
      headers: { "OpenAI-Organization": "org-1" },
      timeout: 60,
      proxy: { mode: "node", no_proxy: "" },
    });
    expect(calls[0].headers.get("X-Studio-Client")).toBe("1");
    expect(await screen.findByText("自建网关")).toBeInTheDocument();
    expect(screen.getByText("••••k3y9")).toBeInTheDocument();
    await drawerGone("添加端点");
  });

  it("does not send api_key in per-run mode and hides the key field", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog, { key: "" });
    await user.click(within(dialog).getByRole("radio", { name: "每次运行时输入" }));
    expect(within(dialog).queryByLabelText("API Key")).not.toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    const body = calls[0].body as Record<string, unknown>;
    expect(body).not.toHaveProperty("api_key");
    expect(body).toMatchObject({ key_mode: "per_run", headers: {}, timeout: 60 });
  });

  it("does not send a typed key after switching to no-key mode", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog);
    await user.click(within(dialog).getByRole("radio", { name: "不需要 key" }));
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).not.toHaveProperty("api_key");
    expect(calls[0].body).toMatchObject({ key_mode: "none" });
  });

  it("validates required fields and the base URL scheme before sending", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await within(dialog).findByText("请填写名称")).toBeInTheDocument();
    expect(within(dialog).getByText("请填写 Base URL")).toBeInTheDocument();
    expect(within(dialog).getByText("请输入 API Key")).toBeInTheDocument();
    await fill(user, within(dialog).getByLabelText("Base URL"), "ftp://example.com");
    expect(await within(dialog).findByText("地址必须以 http:// 或 https:// 开头")).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("rejects an Authorization header on the client with the server's wording", async () => {
    const calls = spyRequests("post", "/endpoints");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "添加请求头" }));
    await fill(user, within(dialog).getByLabelText("请求头 1 名称"), "authorization");
    await fill(user, within(dialog).getByLabelText("请求头 1 的值"), "Bearer x");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await within(dialog).findByText("请求头里不能放 Authorization，请用 API Key 字段")).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("shows a server rejection inside the drawer and keeps it open", async () => {
    failRoute("post", "/endpoints", 400, "endpoint.is_platform_gateway");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog);
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await within(dialog).findByText("这是平台网关地址，平台模型无需建端点")).toBeInTheDocument();
    expect(dialog).toBeInTheDocument();
  });

  it("closes on Escape", async () => {
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    fireEvent.keyDown(within(dialog).getByLabelText("名称"), { key: "Escape", keyCode: 27 });
    await drawerGone("添加端点");
  });
});

describe("EndpointDrawer: edit", () => {
  async function openEdit(user: User, name = "OpenAI 官方") {
    await user.click(await screen.findByRole("button", { name: `编辑 ${name}` }));
    return await drawerTitled("编辑端点");
  }

  it("omits api_key when the saved key is untouched and sends the revision", async () => {
    const calls = spyRequests("put", `/endpoints/${OPENAI}`);
    const { user } = renderRoute("/endpoints");
    const dialog = await openEdit(user);
    expect(within(dialog).getByText("已保存 ••••x9Qa")).toBeInTheDocument();
    expect(within(dialog).queryByLabelText("API Key")).not.toBeInTheDocument();
    expect(within(dialog).getByLabelText("请求头 1 名称")).toHaveValue("OpenAI-Organization");
    const name = within(dialog).getByLabelText("名称");
    await user.clear(name);
    await fill(user, name, "OpenAI 正式");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toEqual({
      name: "OpenAI 正式",
      base_url: "https://api.openai.com/v1",
      key_mode: "saved",
      headers: { "OpenAI-Organization": "org-123" },
      timeout: 60,
      proxy: { mode: "node", no_proxy: "" },
      revision: 2,
    });
    expect(await screen.findByText("OpenAI 正式")).toBeInTheDocument();
  });

  it("sends the new key only after Replace", async () => {
    const calls = spyRequests("put", `/endpoints/${OPENAI}`);
    const { user } = renderRoute("/endpoints");
    const dialog = await openEdit(user);
    await user.click(within(dialog).getByRole("button", { name: "更换" }));
    await fill(user, within(dialog).getByLabelText("API Key"), "sk-brand-new-7777");
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).toMatchObject({ api_key: "sk-brand-new-7777", revision: 2 });
    expect(await screen.findByText("••••7777")).toBeInTheDocument();
  });

  it("warns that switching away from saved clears the key and does not send one", async () => {
    const calls = spyRequests("put", `/endpoints/${OPENAI}`);
    const { user } = renderRoute("/endpoints");
    const dialog = await openEdit(user);
    await user.click(within(dialog).getByRole("radio", { name: "不需要 key" }));
    expect(within(dialog).getByText("保存后会清除已保存的 key（••••x9Qa）。")).toBeInTheDocument();
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    expect(calls[0].body).not.toHaveProperty("api_key");
    expect(calls[0].body).toMatchObject({ key_mode: "none" });
    await waitFor(() => expect(screen.queryByText("••••x9Qa")).not.toBeInTheDocument());
  });

  it("offers to load the latest version on a revision conflict", async () => {
    const current = {
      id: OPENAI,
      name: "别人改过的名字",
      base_url: "https://api.openai.com/v1",
      key_mode: "saved",
      has_api_key: true,
      api_key_last4: "x9Qa",
      headers: {},
      timeout: 90,
      models_cache: null,
      created_at: "2026-10-21T15:00:00+08:00",
      updated_at: "2026-10-21T16:00:00+08:00",
      revision: 3,
    };
    server.use(
      http.put(`*/api/v1/studio/endpoints/${OPENAI}`, () =>
        HttpResponse.json(
          { error: { code: "studio.revision_conflict", message: "modified", params: { current }, details: [] } },
          { status: 409 },
        ),
      ),
    );
    const { user } = renderRoute("/endpoints");
    const dialog = await openEdit(user);
    await user.click(within(dialog).getByRole("button", { name: "保存" }));
    expect(await screen.findByRole("button", { name: "载入最新" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "载入最新" }));
    await waitFor(() => expect(within(dialog).getByLabelText("名称")).toHaveValue("别人改过的名字"));
    expect(within(dialog).getByLabelText("超时（秒）")).toHaveValue("90");
  });
});

describe("EndpointDrawer: test connection", () => {
  it("tests an unsaved config and shows models and chat results", async () => {
    const calls = spyRequests("post", "/endpoints/test");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog);
    await fill(user, within(dialog).getByRole("combobox", { name: "测试用模型名" }), "gpt-4o");
    await user.click(within(dialog).getByRole("checkbox", { name: "同时发一条 1-token 对话" }));
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));

    const models = await within(dialog).findByRole("group", { name: "模型列表" });
    expect(within(models).getByText("成功")).toBeInTheDocument();
    expect(within(models).getByText("HTTP 200")).toBeInTheDocument();
    expect(within(models).getByText("312 ms")).toBeInTheDocument();
    expect(within(models).getByText("gpt-4o-mini")).toBeInTheDocument();
    const chat = within(dialog).getByRole("group", { name: "对话测试" });
    expect(within(chat).getByText("成功")).toBeInTheDocument();
    expect(within(chat).getByText("820 ms")).toBeInTheDocument();
    expect(within(chat).getByText("gpt-4o")).toBeInTheDocument();
    expect(calls[0].body).toEqual({
      name: "自建网关",
      base_url: "https://gw.example.com/v1/",
      key_mode: "saved",
      api_key: "sk-secret-k3y9",
      headers: {},
      timeout: 60,
      proxy: { mode: "node", no_proxy: "" },
      model: "gpt-4o",
      chat: true,
    });
  });

  it("reports an unreachable address", async () => {
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog, { url: "https://unreachable.example.com/v1" });
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    const models = await within(dialog).findByRole("group", { name: "模型列表" });
    expect(within(models).getByText("失败")).toBeInTheDocument();
    expect(within(models).getByText("连接失败（地址不可达或 DNS 解析失败）")).toBeInTheDocument();
    expect(within(models).getByText("5000 ms")).toBeInTheDocument();
  });

  it("reports a rejected key with the HTTP status", async () => {
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await fillBasics(user, dialog, { key: "sk-bad-key" });
    await user.click(within(dialog).getByRole("checkbox", { name: "同时发一条 1-token 对话" }));
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    const models = await within(dialog).findByRole("group", { name: "模型列表" });
    expect(within(models).getByText("HTTP 401")).toBeInTheDocument();
    expect(within(models).getByText("认证失败（401/403），请检查 API Key")).toBeInTheDocument();
    expect(within(dialog).getByText("已跳过（模型列表请求失败）")).toBeInTheDocument();
  });

  it("does not call the API while the form is invalid", async () => {
    const calls = spyRequests("post", "/endpoints/test");
    const { user } = renderRoute("/endpoints");
    const dialog = await openAdd(user);
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    expect(await within(dialog).findByText("请填写 Base URL")).toBeInTheDocument();
    expect(calls).toHaveLength(0);
  });

  it("uses the saved endpoint when nothing changed and its stored key after edits", async () => {
    const saved = spyRequests("post", `/endpoints/${OPENAI}/test`);
    const unsaved = spyRequests("post", "/endpoints/test");
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "编辑 OpenAI 官方" }));
    const dialog = await drawerTitled("编辑端点");
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    expect(await within(dialog).findByRole("group", { name: "模型列表" })).toBeInTheDocument();
    expect(saved).toHaveLength(1);
    expect(unsaved).toHaveLength(0);

    // Edited form, key untouched: the form's config with endpoint_id, so the server uses the stored key.
    await fill(user, within(dialog).getByLabelText("名称"), "x");
    const testButton = within(dialog).getByRole("button", { name: "测试连接" });
    expect(testButton).toBeEnabled();
    await user.click(testButton);
    await waitFor(() => expect(unsaved).toHaveLength(1));
    expect(unsaved[0].body).toMatchObject({ name: "OpenAI 官方x", key_mode: "saved", endpoint_id: OPENAI });
    expect(unsaved[0].body).not.toHaveProperty("api_key");
    expect(saved).toHaveLength(1);
    expect(await within(dialog).findByRole("group", { name: "模型列表" })).toBeInTheDocument();
    expect(within(dialog).queryByRole("alert")).not.toBeInTheDocument();

    // Another host: the stored key is not sent there; the server says so.
    await user.clear(within(dialog).getByLabelText("Base URL"));
    await fill(user, within(dialog).getByLabelText("Base URL"), "https://elsewhere.example/v1");
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    await waitFor(() => expect(unsaved).toHaveLength(2));
    expect(await within(dialog).findByText(/已保存的 key 只会发往该端点原来的主机/)).toBeInTheDocument();

    await user.click(within(dialog).getByRole("button", { name: "更换" }));
    await fill(user, within(dialog).getByLabelText("API Key"), "sk-other-5555");
    await user.click(within(dialog).getByRole("button", { name: "测试连接" }));
    await waitFor(() => expect(unsaved).toHaveLength(3));
    expect(unsaved[2].body).toMatchObject({ api_key: "sk-other-5555", key_mode: "saved", endpoint_id: OPENAI });
  });

  it("tests a saved endpoint from the table", async () => {
    const calls = spyRequests("post", `/endpoints/${OPENAI}/test`);
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "测试 OpenAI 官方" }));
    const dialog = (await screen.findByText("测试连接：OpenAI 官方")).closest('[role="dialog"]') as HTMLElement;
    const models = await within(dialog).findByRole("group", { name: "模型列表" });
    expect(within(models).getByText("gpt-4o")).toBeInTheDocument();
    expect(calls).toHaveLength(1);
  });
});

describe("EndpointsPage: delete", () => {
  it("removes an unused endpoint after confirmation", async () => {
    const calls = spyRequests("delete", `/endpoints/${DEEPSEEK}`);
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "删除 DeepSeek" }));
    expect(await screen.findByText("确定删除端点“DeepSeek”？")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "删除" }));
    await waitFor(() => expect(calls).toHaveLength(1));
    await waitFor(() => expect(screen.queryByRole("button", { name: "编辑 DeepSeek" })).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "编辑 OpenAI 官方" })).toBeInTheDocument();
  });

  it("shows who still uses the endpoint on a 409 and keeps the row", async () => {
    // The mock answers 409 studio.in_use because a queued task uses the OpenAI endpoint.
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "删除 OpenAI 官方" }));
    await user.click(await screen.findByRole("button", { name: "删除" }));
    expect(await screen.findByText("仍被引用，不能删除：st-20261021-153500-c4d5")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "编辑 OpenAI 官方" })).toBeInTheDocument();
  });

  it("shows an injected 409 with several users", async () => {
    failRoute("delete", `/endpoints/${DEEPSEEK}`, 409, "studio.in_use", { used_by: ["st-1", "tpl-2"] });
    const { user } = renderRoute("/endpoints");
    await user.click(await screen.findByRole("button", { name: "删除 DeepSeek" }));
    await user.click(await screen.findByRole("button", { name: "删除" }));
    expect(await screen.findByText("仍被引用，不能删除：st-1, tpl-2")).toBeInTheDocument();
  });
});
