import assert from "node:assert/strict";
import { afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { createI18n } from "./helpers/dom.ts";
import { policy } from "./helpers/computeContainerFixtures.ts";
import { installPullFake } from "./helpers/pullFake.ts";
import type { ComputeContainerPolicyChange } from "../src/computeContainerApi.ts";

const { i18n } = await createI18n(["settings", "common"]);
const { cleanup, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { api } = await import("../src/api.ts");
const { outboundPolicyApi } = await import("../src/outboundPolicyApi.ts");
const { default: Card } = await import("../src/pages/settings/computeContainers/ImageRepositoryCard.tsx");

const HOST = "registry.example.com:5000";
const originalPolicy = { ...outboundPolicyApi };
let fake: ReturnType<typeof installPullFake>;
let saves: ComputeContainerPolicyChange[];
beforeEach(() => {
  saves = [];
  outboundPolicyApi.get = async () => ({ restrict_private_hosts: false, allow_private_hosts: [], editable: true, revision: "r1" });
});
afterEach(() => { cleanup(); fake.restore(); Object.assign(outboundPolicyApi, originalPolicy); });

function Site({ repository }: { repository: string }) {
  const [current, setCurrent] = React.useState(policy({ image_repository: repository, image_repository_login_host: repository.split("/")[0] }));
  return <Card policy={current} save={async (change) => {
    saves.push(change);
    const next = { ...current, ...change, image_repository_login_host: (change.image_repository ?? "").split("/")[0] };
    setCurrent(next);
    return next;
  }} />;
}
const show = (credentials: { id: number; host: string; username: string; has_secret: boolean; secret?: string }[], repository = `${HOST}/team/saved`) => {
  fake = installPullFake(api as unknown as Record<string, unknown>, { credentials });
  render(<MemoryRouter><I18nextProvider i18n={i18n}><Site repository={repository} /></I18nextProvider></MemoryRouter>);
  return userEvent.setup();
};
const login = async (host = HOST) => within(await screen.findByRole("group", { name: `Login to ${host}` }));

test("a registry without a login gets one in place, for its own host, and the policy is not saved along", async () => {
  const user = show([{ id: 1, host: "registry.example.com", username: "other-port", has_secret: true }]);
  assert.ok((await login()).getByText("No credential"), "another port is another registry");
  await user.click((await login()).getByRole("button", { name: "Add credential" }));
  const drawer = within(await screen.findByRole("dialog"));
  const host = drawer.getByLabelText("Host") as HTMLInputElement;
  assert.equal(host.value, HOST);
  assert.equal(host.readOnly, true);
  assert.equal(drawer.queryByRole("radio"), null, "a registry's login is never a site token");
  await user.type(drawer.getByLabelText("Username"), "pusher");
  await user.type(drawer.getByLabelText("Password"), "hunter2{Enter}");
  await waitFor(() => assert.equal(screen.queryByRole("dialog"), null));
  await waitFor(async () => assert.ok((await login()).getByText("User name pusher")));
  assert.deepEqual(saves, []);
});

test("a stored login is shown, tried and edited", async () => {
  const user = show([{ id: 7, host: HOST, username: "pusher", has_secret: true, secret: "good" }]);
  await user.click((await login()).getByRole("button", { name: "Test login" }));
  await (await login()).findByText("Login succeeded");
  assert.ok((await login()).getByText(/not the right to push/));
  await user.click((await login()).getByRole("button", { name: "Edit credential" }));
  const drawer = within(await screen.findByRole("dialog"));
  assert.equal((drawer.getByLabelText("Host") as HTMLInputElement).readOnly, true);
  assert.equal((drawer.getByLabelText("Username") as HTMLInputElement).value, "pusher");
});

test("a rejected login says so in the card", async () => {
  const host = "bad.registry.example";
  const user = show([{ id: 7, host, username: "pusher", has_secret: true }], `${host}/saved`);
  await user.click((await login(host)).getByRole("button", { name: "Test login" }));
  await (await login(host)).findByText(i18n.t("apiError.CREDENTIAL_LOGIN_REJECTED", { ns: "common", host }));
});

test("a model site's token is no login of a registry", async () => {
  show([{ id: 7, host: HOST, username: "", has_secret: true }]);
  const group = await login();
  assert.ok(group.getByText(/a model site's token/));
  assert.equal(group.getByRole("link", { name: "Open credentials" }).getAttribute("href"), "/settings#pull-credentials");
  assert.equal(group.queryByRole("button"), null);
});

test("the login follows the saved address, not the typed one", async () => {
  const user = show([], "");
  const address = await screen.findByLabelText("Repository");
  assert.equal(screen.queryByRole("group"), null, "no repository, no login");
  await user.type(address, `${HOST}/team/saved`);
  assert.ok(screen.getByText(/Save the address/));
  assert.equal(screen.queryByRole("group", { name: /Login to/ }), null);
  await user.click(screen.getByRole("button", { name: "Save" }));
  assert.ok((await login()).getByText("No credential"));
  assert.equal(screen.queryByText(/Save the address/), null);
});

test("credentials that cannot be read are not taken for missing ones", async () => {
  fake = installPullFake(api as unknown as Record<string, unknown>, { credentials: [{ id: 7, host: HOST, username: "pusher", has_secret: true }] });
  fake.failNext("credentials", new Error("forbidden"));
  render(<MemoryRouter><I18nextProvider i18n={i18n}><Site repository={`${HOST}/team/saved`} /></I18nextProvider></MemoryRouter>);
  const user = userEvent.setup();
  await screen.findByText("The credentials could not be read");
  assert.equal(screen.queryByText("No credential"), null);
  await user.click(screen.getByRole("button", { name: "Retry" }));
  assert.ok((await login()).getByText("User name pusher"));
});
