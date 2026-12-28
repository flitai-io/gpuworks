import assert from "node:assert/strict";
import { after, afterEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { sleepableSingleNode } from "./helpers/deploymentCapabilities.ts";
import type { Deployment } from "../src/api.ts";

const closeChannels = trackMessageChannels();
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { Dialog, DialogContent, DialogTitle } = await import("../src/components/ui/dialog.tsx");
const { api } = await import("../src/api.ts");
const { deploymentScheduleApi } = await import("../src/deploymentScheduleApi.ts");
const { default: DeploymentDetailActions } = await import("../src/pages/DeploymentLifecycleActions.tsx");
const { default: ScheduleSection } = await import("../src/pages/DeploymentSchedule.tsx");

const dep = { id: 27, name: "model-27", desired_state: "active", replicas: 2, ...sleepableSingleNode } as Deployment;
const originalStop = api.stopDeployment;
const originalCreate = deploymentScheduleApi.create;
afterEach(() => {
  cleanup();
  api.stopDeployment = originalStop;
  deploymentScheduleApi.create = originalCreate;
});
after(closeChannels);

for (const language of ["en", "zh"] as const) {
  const { i18n, locale } = await createI18n(["deployments"], language);
  const { detail, automation: { schedule } } = locale.deployments;

  test(language + " restart confirmation covers the detail drawer", async () => {
    const actions = { primary: [], menu: [], terminal: { key: "terminal", label: locale.deployments.instanceTerminal.open, onClick() {} } };
    render(<I18nextProvider i18n={i18n}><Dialog open><DialogContent placement="right">
      <DialogTitle>{dep.name}</DialogTitle>
      <DeploymentDetailActions dep={dep} actions={actions} onChanged={() => {}} deleteButton={null} />
    </DialogContent></Dialog></I18nextProvider>);
    await userEvent.setup().click(screen.getByRole("button", { name: detail.restart.action }));
    await screen.findByRole("dialog", { name: detail.restart.confirmTitle });
    assert.equal(document.querySelectorAll('[data-slot="dialog-backdrop"]').length, 2);
  });

  test(language + " stop requires confirmation, stays open while pending and targets only the selected deployment", async () => {
    const user = userEvent.setup();
    const requests: number[] = [];
    let finish!: () => void;
    const pending = new Promise<void>(resolve => { finish = resolve; });
    api.stopDeployment = async id => { requests.push(id); await pending; };
    let refreshed = 0;
    const actions = { primary: [], menu: [], terminal: { key: "terminal", label: locale.deployments.instanceTerminal.open, onClick() {} } };
    render(<I18nextProvider i18n={i18n}>
      <DeploymentDetailActions dep={dep} actions={actions} onChanged={() => { refreshed++; }} deleteButton={null} />
    </I18nextProvider>);
    const stop = screen.getByRole("button", { name: detail.stop });
    await user.click(stop);
    await user.keyboard("{Escape}");
    assert.equal(Boolean(screen.queryByRole("dialog")), false);
    assert.deepEqual(requests, []);
    await user.click(stop);
    const dialog = await screen.findByRole("dialog", { name: detail.stopConfirm });
    const submit = within(dialog).getByRole("button", { name: detail.stop });
    fireEvent.click(submit);
    fireEvent.click(submit);
    assert.deepEqual(requests, [27]);
    assert.equal(submit.getAttribute("aria-busy"), "true");
    for (const name of [detail.cancel, locale.common.actions.close]) {
      const button = within(dialog).getByRole("button", { name }) as HTMLButtonElement;
      assert.equal(button.disabled, true);
      fireEvent.click(button);
    }
    fireEvent.keyDown(dialog, { key: "Escape", code: "Escape" });
    assert.ok(screen.getByRole("dialog"));
    assert.equal(refreshed, 0);
    finish();
    await waitFor(() => assert.equal(refreshed, 1));
    assert.equal(Boolean(screen.queryByRole("dialog")), false);
  });

  test(language + " schedule keeps the draft on refresh, discards on cancel and sends the chosen sleep level once", async () => {
    const user = userEvent.setup();
    const requests: unknown[] = [];
    let finish!: () => void;
    const pending = new Promise<void>(resolve => { finish = resolve; });
    deploymentScheduleApi.create = async (id, body) => {
      requests.push([id, body]);
      await pending;
      return { ...body, id: 8, enabled: true };
    };
    let loads = 0;
    const view = () => <I18nextProvider i18n={i18n}>
      <ScheduleSection dep={{ ...dep }} schedules={{ rows: [], error: "", load: async () => { loads++; } }} />
    </I18nextProvider>;
    const { rerender } = render(view());
    const add = screen.getByRole("button", { name: schedule.add });
    await user.click(add);
    const time = () => within(screen.getByRole("dialog")).getByLabelText(schedule.field.time) as HTMLInputElement;
    fireEvent.change(time(), { target: { value: "18:15" } });
    rerender(view());
    assert.equal(time().value, "18:15");
    await user.click(screen.getByRole("button", { name: detail.cancel }));
    assert.deepEqual(requests, []);
    await user.click(add);
    assert.equal(time().value, "");
    fireEvent.change(time(), { target: { value: "21:30" } });
    await user.click(screen.getByRole("combobox", { name: schedule.field.sleep_level }));
    await user.click(await screen.findByRole("option", { name: i18n.t("deployments:automation.level.1") }));
    const save = screen.getByRole("button", { name: schedule.save });
    fireEvent.click(save);
    fireEvent.click(save);
    await user.keyboard("{Escape}");
    assert.equal(Boolean(screen.queryByRole("dialog")), true);
    assert.deepEqual(requests, [[27, {
      action: "sleep", weekdays: [1, 2, 3, 4, 5], time: "21:30", timezone: "", sleep_level: 1, enabled: true,
    }]]);
    assert.equal(loads, 0);
    finish();
    await waitFor(() => assert.equal(loads, 1));
    assert.equal(Boolean(screen.queryByRole("dialog")), false);
  });
}

test("stop confirmation covers the drawer while the request is pending", async () => {
  const { i18n, locale } = await createI18n(["deployments"], "en");
  const { detail } = locale.deployments;
  let finish!: () => void;
  api.stopDeployment = () => new Promise<void>(resolve => { finish = resolve; });
  const actions = { primary: [], menu: [], terminal: { key: "terminal", label: locale.deployments.instanceTerminal.open, onClick() {} } };
  render(<I18nextProvider i18n={i18n}><Dialog open><DialogContent placement="right">
    <DialogTitle>{dep.name}</DialogTitle>
    <DeploymentDetailActions dep={dep} actions={actions} onChanged={() => {}} deleteButton={null} />
  </DialogContent></Dialog></I18nextProvider>);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: detail.stop }));
  const modal = await screen.findByRole("dialog", { name: detail.stopConfirm });
  await user.click(within(modal).getByRole("button", { name: detail.stop }));
  assert.equal(document.querySelectorAll('[data-slot="dialog-backdrop"]').length, 2);
  finish();
  await waitFor(() => assert.equal(modal.isConnected, false));
});
