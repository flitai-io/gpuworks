import React from "react";
import { I18nextProvider } from "react-i18next";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { afterEach, test } from "node:test";
import { chatCatalog, controllableSSE, dom, i18n, locale, originalFetch, renderChat, sendPrompt, serveStreams } from "./helpers/playgroundChat.tsx";

const { act, cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const { PREVIEW_SANDBOX, RESTRICTED_CSP, PREVIEW_MESSAGE_SOURCE } = await import("../src/pages/playground/previewSandbox.ts");
const p = locale.playground.preview as Record<string, string>;
const chat = locale.playground.chat as Record<string, string>;

Object.defineProperty(globalThis, "DOMParser", { value: dom.window.DOMParser, configurable: true });
Object.defineProperty(globalThis, "MessageEvent", { value: dom.window.MessageEvent, configurable: true });

const opened: unknown[][] = [];
const originalOpen = dom.window.open;
dom.window.open = ((...args: unknown[]) => { opened.push(args); return null; }) as typeof dom.window.open;

afterEach(() => {
  cleanup();
  dom.window.sessionStorage.clear();
  globalThis.fetch = originalFetch;
  opened.length = 0;
});
process.on("exit", () => { dom.window.open = originalOpen; });

const page = "<!doctype html>\n<html><body><h1>Counter</h1><script>let n = 0;</script></body></html>";
const previewButtons = () => screen.queryAllByRole("button", { name: p.open });
const drawer = () => screen.getByRole("dialog", { name: p.title });
const frame = () => drawer().querySelector("iframe");

// The frame's messages arrive on the parent window with the frame as source.
function fromFrame(data: unknown, source: Window | null = frame()!.contentWindow) {
  act(() => { dom.window.dispatchEvent(new dom.window.MessageEvent("message", { data, source: source as never })); });
}

async function streamingHTMLBlock(catalog = chatCatalog(), role = "admin") {
  const stream = controllableSSE();
  serveStreams([stream], { role });
  const user = await renderChat(catalog);
  await sendPrompt(user, "make a page");
  stream.push("Here it is:\n\n```html\n<!doctype html>\n<html><body><h1>Counter</h1>");
  await waitFor(() => assert.equal(previewButtons().length, 1));
  return { stream, user };
}

async function finishedHTMLBlock(catalog = chatCatalog(), role = "admin") {
  const { stream, user } = await streamingHTMLBlock(catalog, role);
  stream.push("<script>let n = 0;</script></body></html>\n```\n\nEnjoy.");
  stream.end();
  await screen.findByText("Enjoy.");
  await user.click(previewButtons()[0]);
  await waitFor(() => assert.ok(frame(), "frame rendered"));
  return { user };
}

test("only html-like blocks in replies get a preview button", async () => {
  const stream = controllableSSE();
  serveStreams([stream]);
  const user = await renderChat();
  await sendPrompt(user, "two blocks");
  stream.push("```python\nprint(1)\n```\n\n```svg\n<svg></svg>\n```\n\n```HTML\n<p>x</p>\n```\n");
  stream.end();
  await screen.findByText("print(1)");
  const headers = [...document.querySelectorAll(".markdown-code-header")];
  assert.deepEqual(headers.map((header) => [header.querySelector(".markdown-code-language")?.textContent, !!within(header as HTMLElement).queryByRole("button", { name: p.open })]), [
    ["python", false], ["svg", true], ["html", true],
  ]);
});

test("a block still streaming shows its source and renders once its fence closes", async () => {
  const { stream, user } = await streamingHTMLBlock();
  await user.click(previewButtons()[0]);
  assert.ok(within(drawer()).getByText(p.generating));
  assert.equal(frame(), null, "no frame for half a document");
  assert.match(drawer().querySelector("pre.playground-preview-source")?.textContent ?? "", /<h1>Counter<\/h1>$/);
  stream.push("<p>more</p>");
  await waitFor(() => assert.match(drawer().querySelector("pre.playground-preview-source")?.textContent ?? "", /<p>more<\/p>$/));
  stream.push("</body></html>\n```\n");
  await waitFor(() => assert.ok(frame()));
  const rendered = frame()!;
  assert.equal(rendered.getAttribute("sandbox"), PREVIEW_SANDBOX);
  assert.equal(rendered.getAttribute("sandbox"), "allow-scripts allow-modals allow-downloads");
  const srcdoc = rendered.getAttribute("srcdoc") ?? "";
  assert.ok(srcdoc.includes(`content="${RESTRICTED_CSP}"`), "restrictive CSP injected");
  assert.match(srcdoc, /<p>more<\/p>/);
  assert.equal(within(drawer()).queryByText(p.generating), null);
  // Text after the block does not touch the rendered frame.
  stream.push("\n\nA closing remark.");
  await screen.findByText("A closing remark.");
  assert.ok(frame() === rendered, "the frame is not re-rendered by later text");
  stream.end();
});

test("an administrator's network switch removes the CSP but never the sandbox", async () => {
  await finishedHTMLBlock(chatCatalog({ html_preview: { allow_network: true } }));
  const rendered = frame()!;
  assert.equal(rendered.getAttribute("sandbox"), PREVIEW_SANDBOX);
  assert.doesNotMatch(rendered.getAttribute("srcdoc") ?? "", /Content-Security-Policy/);
  assert.ok(within(drawer()).getByText(p.noteOpen));
});

test("a blocked request is explained; non-admins are told to ask an administrator", async () => {
  await finishedHTMLBlock(chatCatalog(), "user");
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "connect-src", uri: "https://api.example.com/v1/weather" });
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "connect-src", uri: "https://api.example.com/v1/other" });
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "img-src", uri: "http://10.0.0.5/logo.png" });
  const alert = await within(drawer()).findByText(p.blocked.replace("{{targets}}", "api.example.com, 10.0.0.5"));
  assert.ok(alert);
  assert.match(within(drawer()).getByText(p.askAdmin).textContent ?? "", /Settings → Network & security → Security/);
  assert.equal(within(drawer()).queryByRole("link", { name: p.openSettings }), null);
});

test("an administrator gets a link to the security setting", async () => {
  const { user } = await finishedHTMLBlock();
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "connect-src", uri: "wss://socket.example/feed" });
  const link = await within(drawer()).findByRole("link", { name: p.openSettings });
  assert.equal(link.textContent, "Open Settings → Network & security → Security");
  assert.equal(link.getAttribute("href"), "/settings#security");
  await user.click(link);
  assert.equal((await screen.findByTestId("where")).textContent, "/settings#security");
});

test("messages that are not from the frame, or not in a known shape, are ignored", async () => {
  await finishedHTMLBlock();
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "connect-src", uri: "https://spoof.example/" }, dom.window as unknown as Window);
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", uri: 42 });
  fromFrame({ type: "open", url: "https://example.com/" });
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(within(drawer()).queryByText(/request was blocked/), null);
  assert.equal(screen.queryByRole("dialog", { name: p.openLinkTitle }), null);
  assert.equal(opened.length, 0);
});

test("a link from the page opens in a new tab only after the user confirms it", async () => {
  const { user } = await finishedHTMLBlock();
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "javascript:alert(1)" });
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(screen.queryByText(p.openLinkTitle), null, "non-http links are dropped");
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "http://intranet.example/admin" });
  const dialog = await screen.findByRole("dialog", { name: p.openLinkTitle });
  assert.ok(within(dialog).getByText("http://intranet.example/admin"));
  assert.equal(opened.length, 0, "nothing opens before confirming");
  await user.click(within(dialog).getByRole("button", { name: p.openLink }));
  assert.deepEqual(opened, [["http://intranet.example/admin", "_blank", "noopener,noreferrer"]]);
});

test("cancelling or escaping the link confirmation keeps the preview open without opening the link", async () => {
  const { user } = await finishedHTMLBlock();
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "https://example.com/cancel-me" });
  const dialog = await screen.findByRole("dialog", { name: p.openLinkTitle });
  await user.click(within(dialog).getByRole("button", { name: p.cancel }));
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: p.openLinkTitle }), null));
  assert.equal(opened.length, 0);
  assert.ok(drawer(), "preview drawer remains open after cancel");

  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "https://example.com/escape-me" });
  const second = await screen.findByRole("dialog", { name: p.openLinkTitle });
  const cancelButton = within(second).getByRole("button", { name: p.cancel });
  cancelButton.focus();
  fireEvent.keyDown(cancelButton, { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.equal(screen.queryByRole("dialog", { name: p.openLinkTitle }), null));
  assert.equal(opened.length, 0);
  assert.ok(drawer(), "preview drawer remains open after escaping confirmation");
});

test("with network allowed a link opens directly", async () => {
  await finishedHTMLBlock(chatCatalog({ html_preview: { allow_network: true } }));
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "https://example.com/next" });
  await waitFor(() => assert.deepEqual(opened, [["https://example.com/next", "_blank", "noopener,noreferrer"]]));
  assert.equal(screen.queryByText(p.openLinkTitle), null);
});

test("a page that navigates itself is put back and the user is told", async () => {
  await finishedHTMLBlock();
  const first = frame()!;
  // jsdom fires the frame's own first load; let it land.
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.equal(within(drawer()).queryByText(p.navigated), null, "the first load is not a navigation");
  fireEvent.load(first);
  assert.ok(await within(drawer()).findByText(p.navigated));
  await waitFor(() => assert.ok(frame() && frame() !== first, "a fresh frame replaces the navigated one"));
  assert.equal(frame()!.getAttribute("srcdoc"), first.getAttribute("srcdoc"));
});

test("with network allowed, navigation inside the frame is left alone", async () => {
  await finishedHTMLBlock(chatCatalog({ html_preview: { allow_network: true } }));
  const first = frame()!;
  await new Promise((resolve) => setTimeout(resolve, 50));
  fireEvent.load(first);
  await new Promise((resolve) => setTimeout(resolve, 50));
  assert.ok(frame() === first);
  assert.equal(within(drawer()).queryByText(p.navigated), null);
});

test("source view, reload and download work on the finished block", async () => {
  const { user } = await finishedHTMLBlock();
  const first = frame()!;
  await user.click(within(drawer()).getByRole("button", { name: p.reload }));
  await waitFor(() => assert.ok(frame() && frame() !== first, "reload mounts a fresh frame"));
  await user.click(within(drawer()).getByText(p.source));
  assert.equal(frame(), null);
  assert.equal(drawer().querySelector("pre.playground-preview-source")?.textContent, page);
  const blobs: Blob[] = [];
  const downloads: string[] = [];
  const createObjectURL = URL.createObjectURL;
  const click = dom.window.HTMLAnchorElement.prototype.click;
  URL.createObjectURL = ((blob: Blob) => { blobs.push(blob); return "blob:preview"; }) as typeof URL.createObjectURL;
  URL.revokeObjectURL = (() => undefined) as typeof URL.revokeObjectURL;
  dom.window.HTMLAnchorElement.prototype.click = function (this: HTMLAnchorElement) { downloads.push(`${this.download} ${this.href}`); };
  try {
    await user.click(within(drawer()).getByRole("button", { name: p.download }));
    assert.deepEqual(downloads, ["preview.html blob:preview"]);
    assert.equal(await blobs[0].text(), page);
    assert.equal(blobs[0].type, "text/html;charset=utf-8");
  } finally {
    URL.createObjectURL = createObjectURL;
    dom.window.HTMLAnchorElement.prototype.click = click;
  }
});

test("a reply that is a bare HTML document can be previewed whole", async () => {
  const stream = controllableSSE();
  serveStreams([stream]);
  const user = await renderChat();
  await sendPrompt(user, "page only");
  stream.push(page);
  stream.end();
  await waitFor(() => assert.equal(previewButtons().length, 1));
  // It reads like a fenced html block: its preview button sits in the block's header.
  const header = document.querySelector(".markdown-code-header") as HTMLElement;
  assert.equal(header.querySelector(".markdown-code-language")?.textContent, "html");
  assert.ok(within(header).getByRole("button", { name: p.open }));
  await user.click(previewButtons()[0]);
  await waitFor(() => assert.ok(frame()));
  assert.match(frame()!.getAttribute("srcdoc") ?? "", /<h1>Counter<\/h1>/);
});

test("a reply that is an SVG image shows as an svg block and previews in an SVG drawer", async () => {
  const stream = controllableSSE();
  serveStreams([stream]);
  const user = await renderChat();
  await sendPrompt(user, "<image> SVG:");
  const svg = "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 8 8\">\n  <text>```</text>\n  <rect width=\"8\" height=\"8\"/>\n</svg>";
  stream.push(svg.slice(0, 40));
  await waitFor(() => assert.equal(previewButtons().length, 1));
  await user.click(previewButtons()[0]);
  const svgDrawer = () => screen.getByRole("dialog", { name: p.titleSvg });
  assert.ok(within(svgDrawer()).getByText(p.generating), "half an image is not rendered");
  stream.push(svg.slice(40));
  stream.end();
  await waitFor(() => assert.ok(svgDrawer().querySelector("iframe")));
  assert.match(svgDrawer().querySelector("iframe")!.getAttribute("srcdoc") ?? "", /<rect width="8" height="8"><\/rect>\n<\/svg>/);
  const blocks = document.querySelectorAll(".markdown-code-block");
  assert.equal(blocks.length, 1, "a backtick run inside the image does not split the block");
  assert.equal(blocks[0].querySelector(".markdown-code-language")?.textContent, "svg");
  assert.equal(blocks[0].querySelector("pre")?.textContent?.replace(/\n$/, ""), svg);
});

test("clearing the conversation closes the preview", async () => {
  const { user } = await finishedHTMLBlock();
  await user.click(screen.getByRole("button", { name: new RegExp(`${chat.clear}$`) }));
  await waitFor(() => assert.ok(screen.queryByRole("dialog", { name: p.title }) === null, "drawer gone"));
});

test("Escape in View Code closes only that dialog and keeps the preview source selected", async () => {
  const { user } = await finishedHTMLBlock();
  await user.click(within(drawer()).getByText(p.source));
  await user.click(screen.getByRole("button", { name: locale.playground.pane.viewCode }));
  const code = await screen.findByRole("dialog", { name: locale.playground.code.title });
  await user.click(within(code).getByRole("tab", { name: "Python" }));
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(code.isConnected, false));
  assert.equal(drawer().querySelector("pre")?.textContent, page);
});

test("Escape in the AI assistant closes it without reloading a full-screen preview", async () => {
  const { AssistantProvider } = await import("../src/assistant/AssistantContext.tsx");
  const { default: AssistantPanel } = await import("../src/assistant/AssistantPanel.tsx");
  const { HtmlPreviewProvider, PreviewAction } = await import("../src/pages/playground/HtmlPreview.tsx");
  const { createI18n } = await import("./helpers/dom.ts");
  const { i18n: zh, locale: labels } = await createI18n(["playground", "ai"], "zh");
  const user = (await import("@testing-library/user-event")).default.setup();
  globalThis.fetch = async (input) => {
    if (String(input).endsWith("/auth/me")) return Response.json({ id: 1, role: "admin" });
    assert.ok(String(input).endsWith("/api/v1/ai/available"));
    return Response.json({ available: false });
  };
  render(<I18nextProvider i18n={zh}><AssistantProvider>
    <HtmlPreviewProvider allowNetwork={false}>
      <PreviewAction previewKey="page" language="html" code={page} complete />
    </HtmlPreviewProvider>
    <AssistantPanel />
  </AssistantProvider></I18nextProvider>);
  const preview = labels.playground.preview;
  await user.click(screen.getByRole("button", { name: preview.open }));
  await user.click(await screen.findByRole("button", { name: preview.fullscreen }));
  const original = screen.getByTitle(preview.frameTitle);
  await user.keyboard("{Control>}i{/Control}");
  const editor = await screen.findByRole("textbox", { name: labels.ai.panel.input });
  assert.match(original.closest<HTMLElement>('[role="dialog"]')!.style.maxWidth, /--side-drawer-max-width/);
  await user.click(editor);
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(editor.isConnected, false));
  assert.ok(screen.getByTitle(preview.frameTitle) === original);
  assert.ok(screen.getByRole("button", { name: preview.exitFullscreen }));
});

test("Escape from a sibling assistant editor reaches its handler and preserves the preview", async () => {
  const { user } = await finishedHTMLBlock();
  const original = frame();
  // Exercise native bubbling independently of Zeron's own dialog key handler.
  const panel = document.createElement("div");
  panel.className = "assistant-panel";
  const editor = document.createElement("textarea");
  panel.append(editor);
  document.body.append(panel);
  const dismiss = (event: KeyboardEvent) => {
    if (event.key === "Escape" && event.target === editor) panel.remove();
  };
  window.addEventListener("keydown", dismiss);
  try {
    await user.click(editor);
    await user.keyboard("{Escape}");
    assert.equal(panel.isConnected, false);
    assert.ok(frame() === original);
  } finally {
    window.removeEventListener("keydown", dismiss);
    panel.remove();
  }
});

test("Escape closes the preview", async () => {
  await finishedHTMLBlock();
  const reload = within(drawer()).getByRole("button", { name: p.reload });
  reload.focus();
  fireEvent.keyDown(reload, { key: "Escape", code: "Escape", keyCode: 27 });
  await waitFor(() => assert.ok(screen.queryByRole("dialog", { name: p.title }) === null, "drawer gone"));
});

test("reload is disabled while streaming and fullscreen toggles the drawer width", async () => {
  const { stream, user } = await streamingHTMLBlock();
  await user.click(previewButtons()[0]);
  assert.equal((within(drawer()).getByRole("button", { name: p.reload }) as HTMLButtonElement).disabled, true);
  stream.push("</body></html>\n```\n");
  stream.end();
  await waitFor(() => assert.equal((within(drawer()).getByRole("button", { name: p.reload }) as HTMLButtonElement).disabled, false));

  await user.click(within(drawer()).getByRole("button", { name: p.fullscreen }));
  assert.ok(within(drawer()).getByRole("button", { name: p.exitFullscreen }));
  assert.equal(drawer().style.width, "100%");
  assert.equal(drawer().style.maxWidth, "100vw");
  await user.click(within(drawer()).getByRole("button", { name: p.exitFullscreen }));
  assert.ok(within(drawer()).getByRole("button", { name: p.fullscreen }));
  assert.equal(drawer().style.width, "960px");
  assert.equal(drawer().style.maxWidth, "var(--side-drawer-max-width, calc(100vw - 32px))");
});

for (const role of ["admin", "user"] as const) {
  test(`Chinese blocked-preview guidance names the actual settings tab for ${role}`, async () => {
    await finishedHTMLBlock(chatCatalog(), role);
    fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "blocked", directive: "connect-src", uri: "https://api.example.com/" });
    i18n.addResourceBundle("zh", "playground", JSON.parse(readFileSync(new URL("../src/i18n/locales/zh/playground.json", import.meta.url), "utf8")));
    try {
      await act(async () => { await i18n.changeLanguage("zh"); });
      if (role === "admin") {
        const link = await screen.findByRole("link", { name: "前往「设置 → 网络与安全 → 安全」" });
        assert.equal(link.getAttribute("href"), "/settings#security");
      } else {
        assert.ok(await screen.findByText(/请联系管理员在「设置 → 网络与安全 → 安全」/));
        assert.ok(!screen.queryByRole("link", { name: /前往「设置/ }));
      }
    } finally { await act(async () => { await i18n.changeLanguage("en"); }); }
  });
}

test("Enter confirms the address being reviewed even when the frame asks for another", async () => {
  const { user } = await finishedHTMLBlock();
  const source = frame()!.contentWindow;
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "https://example.com/a" }, source);
  const dialog = await screen.findByRole("dialog", { name: p.openLinkTitle });
  const open = within(dialog).getByRole("button", { name: p.openLink });
  fromFrame({ source: PREVIEW_MESSAGE_SOURCE, type: "open", url: "https://example.com/b" }, source);
  assert.ok(within(dialog).getByText("https://example.com/a"));
  await waitFor(() => assert.equal(document.activeElement === open, true));
  await user.keyboard("{Enter}");
  assert.deepEqual(opened, [["https://example.com/a", "_blank", "noopener,noreferrer"]]);
});
