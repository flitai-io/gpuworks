import { createI18n, dom } from "./helpers/dom.ts";
import { chooseOption, openSelect } from "./helpers/zeronSelect.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";

for (const name of ["KeyboardEvent", "Document", "AbortController", "AbortSignal"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
const { act, cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { DeployField, DeployForm } = await import("../src/ui-kit/form/DeployForm.tsx");
const { createDeployForm } = await import("../src/ui-kit/form/deployFormStore.ts");
const { OptionSelect } = await import("../src/ui-kit/OptionSelect.tsx");
const { DisabledScope } = await import("../src/ui-kit/DisabledScope.tsx");
const { AutoTextarea } = await import("../src/ui-kit/AutoTextarea.tsx");
await createI18n(["deploy"]);
afterEach(cleanup);

test("a choice renders the numeric draft, normalizes edits, closes on lock and reflects clears", async () => {
  const form = createDeployForm({ image: 1 });
  const changes: unknown[] = [];
  const view = (disabled: boolean) => (
    <DeployForm form={form} onValuesChange={patch => changes.push(patch)}>
      <DisabledScope disabled={disabled}>
        <DeployField name="image" label="Image" normalize={Number}>
          {field => <OptionSelect {...field} placeholder="Choose"
            options={[{ value: "1", label: "One" }, { value: "2", label: "Two" }]} />}
        </DeployField>
      </DisabledScope>
    </DeployForm>
  );
  const { rerender } = render(view(false));
  const trigger = screen.getByRole("combobox", { name: "Image" });
  assert.equal(trigger.textContent, "One");
  await chooseOption(trigger, "Two");
  assert.equal(form.getFieldValue("image"), 2);
  await openSelect(trigger);
  rerender(view(true));
  await waitFor(() => assert.equal(trigger.getAttribute("aria-expanded"), "false"));
  act(() => form.setFieldValue("image", undefined));
  assert.equal(trigger.textContent, "Choose");
  assert.deepEqual(changes, [{ image: 2 }]);
});

test("a JSON editor clears when evaluation drops a value", () => {
  const form = createDeployForm({ json: "{}" });
  render(<DeployForm form={form}><DeployField name="json"><AutoTextarea /></DeployField></DeployForm>);
  const editor = screen.getByRole("textbox") as HTMLTextAreaElement;
  fireEvent.change(editor, { target: { value: "[]" } });
  assert.equal(form.getFieldValue("json"), "[]");
  act(() => form.setFieldValue("json", undefined));
  assert.equal(editor.value, "");
});

test("an initially unstated read-only checkbox follows a later model mount without changing the draft", async () => {
  const { Checkbox } = await import("../src/pages/DeploymentControls.tsx");
  const form = createDeployForm();
  render(<DeployForm form={form}><DeployField name="read_only" valuePropName="checked" noStyle>
    <Checkbox>Read only</Checkbox>
  </DeployField></DeployForm>);
  const box = screen.getByRole("checkbox", { name: "Read only" });
  assert.equal(box.getAttribute("aria-checked"), "false");
  assert.deepEqual(form.getFieldsValue(true), {});
  act(() => form.setFieldValue("read_only", true));
  assert.equal(box.getAttribute("aria-checked"), "true");
  act(() => form.setFieldValue("read_only", undefined));
  assert.equal(box.getAttribute("aria-checked"), "false");
  assert.equal(form.getFieldValue("read_only"), undefined);
});

test("field descriptions can contain a structured composite parameter note", () => {
  render(<DeployForm form={createDeployForm()}>
    <DeployField name="config" extra={<div>From custom arguments</div>}><input /></DeployField>
  </DeployForm>);
  const described = screen.getByRole("textbox").getAttribute("aria-describedby");
  assert.equal(screen.getByText("From custom arguments").parentElement?.id, described);
  assert.equal(screen.getByText("From custom arguments").closest("p") === null, true);
});

test("a named placement strategy labels its radio group without renaming the options", async () => {
  const { RadioGroup, RadioGroupItem } = await import("../src/components/ui/radio-group.tsx");
  const form = createDeployForm({ strategy: "spread" });
  render(<DeployForm form={form}><DeployField name="strategy" label="Strategy">
    <RadioGroup>
      <label><RadioGroupItem value="spread" />Spread</label>
      <label><RadioGroupItem value="binpack" />Binpack</label>
    </RadioGroup>
  </DeployField></DeployForm>);
  assert.ok(Boolean(screen.getByRole("radiogroup", { name: "Strategy" })));
  assert.equal(screen.getByRole("radio", { name: "Spread" }).getAttribute("aria-checked"), "true");
  fireEvent.click(screen.getByRole("radio", { name: "Binpack" }));
  assert.equal(form.getFieldValue("strategy"), "binpack");
});
