import {
  assert, baseAnswer, type Body, chooseTopology, deployLocale, errorText,
  fireEvent, lastOf, openDeployPage, placementNone, recordEvaluate, screen,
  stubFleet, test, vendorLocale, waitFor, within,
} from "./helpers/deployAutoUnitsForm.tsx";

// TestEvaluatePDImageErrorKeepsEmptyRoleList supplies the wire shape.
// Also exercise pre-fix servers (null) and an omitted role list.
const image = "registry.example/vllm:without-mooncake";
const mode = "vllm-ascend-mooncake-hccl";
const refusal = { field: "image", code: "PD_MOONCAKE_IMAGE_UNSUPPORTED", params: { image, mode } };
const failed = { ok: false, warnings: [], argv: null, auto_placed: true };

function expectNoCommand() {
  const { afterChecks, edit, copyAria } = deployLocale.runtimeCommand;
  assert.equal(screen.queryAllByText(afterChecks).length, 1, "waiting for configuration checks");
  assert.equal(document.querySelectorAll(".deploy-rank-launch").length, 0, "no placeholder script");
  for (const name of [edit, copyAria]) {
    const button = screen.getByRole("button", { name }) as HTMLButtonElement;
    assert.equal(button.disabled, true, name);
  }
}

for (const [shape, roles] of [["null", { roles: null }], ["omitted", {}], ["empty", { roles: [] }]] as const) {
  test(`PD image refusal with ${shape} roles keeps the error and both role editors`, async () => {
    stubFleet([{
      uuid: "node-1", name: "GPU Node 1", hostname: "gpu-node-1", state: "online",
      gpu_vendor: "ascend", gpu_count: 2,
      gpus: [0, 1].map((index) => ({ index, name: "Ascend 910B4", vendor: "ascend", arch_id: "910B4", schedulable: true })),
    }]);
    const payloads = recordEvaluate((payload) => (payload as Body).placement?.pd ? {
      ...failed, image, acquisition: { image: { image } }, errors: [refusal],
      pd: { mode, fallback: "decode", kv_load_failure: "fail", ...roles },
    } : baseAnswer);
    await openDeployPage(vendorLocale.ascend);
    await chooseTopology("pd");
    const message = errorText(refusal.code, refusal.params);
    await waitFor(() => assert.ok(document.body.textContent?.includes(message), "missing image error"));
    assert.equal(screen.queryAllByTestId("pd-preview").length, 0, "no empty role card");
    expectNoCommand();

    const pd = deployLocale.pd;
    for (const role of [pd.role.decode, pd.role.prefill]) {
      const input = screen.getByRole("spinbutton", { name: pd.tpAria.replace("{{role}}", role) }) as HTMLInputElement;
      assert.equal(input.disabled, false, role);
    }
    fireEvent.click(screen.getByText(pd.addUnit.replace("{{role}}", pd.role.prefill)));
    await waitFor(() => assert.equal(lastOf(payloads).placement?.pd?.roles.prefill.units.length, 2));
    await waitFor(() => assert.equal(screen.queryAllByText(deployLocale.runtimeCommand.generating).length, 0));
    assert.ok(document.body.textContent?.includes(message), "image error lost after editing");
    expectNoCommand();
  });
}

// TestEvaluateAutoPDCapacityRefusalStaysAPlacementError returns no pd at all.
test("PD placement errors show no single launch until the user switches back to single", async () => {
  recordEvaluate((payload) => (payload as Body).placement?.pd
    ? { ...failed, image: "", errors: [placementNone] }
    : baseAnswer);
  await openDeployPage();
  await chooseTopology("pd");
  const message = errorText(placementNone.code, placementNone.params);
  await waitFor(() => assert.ok(document.body.textContent?.includes(message), "placement error missing"));
  expectNoCommand();

  await chooseTopology("single");
  await screen.findByText(baseAnswer.command.join(" "));
  assert.equal(document.body.textContent?.includes(message), false, "stale placement error");
  const copy = screen.getByRole("button", { name: deployLocale.runtimeCommand.copyAria }) as HTMLButtonElement;
  assert.equal(copy.disabled, false, "single launch is copyable again");
});

test("placement reasons stay visible when no PD rank has a command", async () => {
  // previewPDRank reports the scheduler's refusal on each unit before
  // resolving a launch when the image does not support a dGPU quota.
  const reason = { code: "dgpu_quota_image_unsupported", params: { image: baseAnswer.image } };
  const roles = ["decode", "prefill"].map((role, index) => ({
    role, tp: 1, units: [{ node_uuid: `node-${index + 1}`, fits: false, reason, argv: null }],
  }));
  recordEvaluate((payload) => (payload as Body).placement?.pd ? {
    ...failed, image: baseAnswer.image,
    pd: { mode: "vllm-nixl-ucx", fallback: "decode", kv_load_failure: "fail", roles },
  } : baseAnswer);
  await openDeployPage();
  await chooseTopology("pd");
  const preview = await screen.findByTestId("pd-preview");
  const message = errorText("DGPU_QUOTA_IMAGE_UNSUPPORTED", reason.params);
  assert.equal(within(preview).queryAllByText(message).length, 2, "one reason per role");
  expectNoCommand();
});
