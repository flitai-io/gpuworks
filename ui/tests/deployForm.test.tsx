import { createI18n, dom } from "./helpers/dom.ts";
import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React, { useEffect } from "react";
import type { DeployFormInstance } from "../src/ui-kit/form/DeployForm.tsx";
for (const name of ["KeyboardEvent", "Document", "AbortController", "AbortSignal"] as const) {
  Object.defineProperty(globalThis, name, { value: dom.window[name], configurable: true });
}
Object.defineProperty(dom.window.Element.prototype, "getAnimations", { configurable: true, value: () => [] });
const { act, cleanup, fireEvent, render, screen, waitFor } = await import("@testing-library/react");
const { default: userEvent } = await import("@testing-library/user-event");
const { MemoryRouter } = await import("react-router-dom");
const { Input: ZeronInput } = await import("../src/components/ui/input.tsx");
const { Textarea } = await import("../src/components/ui/textarea.tsx");
const { DeployField, DeployForm, DeployList, useDeployForm, useDeployWatch } =
  await import("../src/ui-kit/form/DeployForm.tsx");
const { createDeployForm } = await import("../src/ui-kit/form/deployFormStore.ts");
const { NumberInput } = await import("../src/ui-kit/NumberInput.tsx");
const { OptionSelect } = await import("../src/ui-kit/OptionSelect.tsx");
const { applyEvaluateFormValues, buildPayload, deploymentQuery } =
  await import("../src/pages/deploy/deployHelpers.ts");
const { default: useDeployEditMode } = await import("../src/pages/deploy/useDeployEditMode.ts");
await createI18n(["deploy"]);
afterEach(cleanup);
const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
{
  const title = "deploy";
  const Item = DeployField;
  const TextInput = ZeronInput;
  const List = DeployList;
  let form: DeployFormInstance;
  let changes: unknown[];
  function Host({ defaults = {}, children }: { defaults?: Record<string, unknown>; children: React.ReactNode }) {
    form = useDeployForm(defaults);
    const changed = (patch: unknown) => changes.push(patch);
    return <DeployForm form={form} onValuesChange={changed}>{children}</DeployForm>;
  }
  test(title + " manual ranks filled in reverse order reach the request and watchers", () => {
    changes = [];
    function Ranks() {
      const nodes = useDeployWatch("distributed_nodes");
      return <output>{JSON.stringify(nodes)}</output>;
    }
    render(<Host defaults={{ nnodes: 2, units_placement: "manual" }}>
      {[0, 1].map(i => <Item key={i} name={["distributed_nodes", i]}><TextInput aria-label={"rank" + i} /></Item>)}
      <Ranks />
    </Host>);
    type("rank1", "b");
    type("rank0", "a");
    assert.deepEqual(form.getFieldValue("distributed_nodes"), ["a", "b"]);
    assert.equal(screen.getByRole("status").textContent, '["a","b"]');
    assert.deepEqual(changes, [{ distributed_nodes: [, "b"] }, { distributed_nodes: ["a"] }]);
    assert.deepEqual(buildPayload(form.getFieldsValue(true)).payload.node_uuids, ["a", "b"]);
  });
  test(title + " a number typed again after the form cleared it is kept, and arrows start over", async () => {
    changes = [];
    render(<Host><Item name="tp"><NumberInput aria-label="tp" min={1} max={16} /></Item></Host>);
    const user = userEvent.setup({ document: dom.window.document });
    const box = screen.getByLabelText("tp") as HTMLInputElement;
    await user.type(box, "4");
    assert.equal(form.getFieldValue("tp"), 4);
    act(() => form.setFieldsValue({ tp: undefined }));
    assert.equal(box.value, "");
    await user.type(box, "4");
    assert.equal(box.value, "4");
    assert.equal(form.getFieldValue("tp"), 4, "the form holds what the box shows");
    act(() => form.setFieldsValue({ tp: undefined }));
    await user.type(box, "{ArrowUp}");
    assert.equal(form.getFieldValue("tp"), 1);
  });
  test(title + " partial validation preserves focus and viewport", async () => {
    render(<Host>
      <Item name="a" rules={[{ required: true, message: "missing" }]}><TextInput aria-label="a" /></Item>
      <Item name="b"><TextInput aria-label="b" /></Item>
    </Host>);
    let scrolled = false;
    screen.getByLabelText("a").scrollIntoView = () => { scrolled = true; };
    const other = screen.getByLabelText("b");
    act(() => other.focus());
    await act(async () => { await assert.rejects(form.validateFields(["a"])); });
    assert.deepEqual(form.getFieldError("a"), ["missing"]);
    assert.equal(document.activeElement === other, true);
    assert.equal(scrolled, false);
  });
  test(title + " replacing a shorter list discards errors from removed empty rows", async () => {
    changes = [];
    render(<Host defaults={{ rows: [{ node: "a" }, {}] }}>
      <List name="rows">{(fields, { add }) => <>
        {fields.map(({ key, name }) => <Item key={key} name={["rows", name, "node"]}
          rules={[{ required: true, message: "empty row" }]}><TextInput aria-label={"node" + name} /></Item>)}
        <button type="button" onClick={() => add({})}>add</button>
      </>}</List>
    </Host>);
    await act(async () => { await assert.rejects(form.validateFields()); });
    assert.deepEqual(form.getFieldError(["rows", 1, "node"]), ["empty row"]);
    act(() => form.setFieldsValue({ rows: [{ node: "c" }] }));
    click("add");
    assert.equal(!!screen.getByLabelText("node1"), true);
    assert.deepEqual(form.getFieldError(["rows", 1, "node"]), []);
    act(() => form.setFields([{ name: ["rows", 1, "node"], errors: ["old row"], touched: true }]));
    act(() => form.setFieldValue("rows", [{ node: "d" }]));
    click("add");
    assert.deepEqual(form.getFieldError(["rows", 1, "node"]), []);
    assert.equal(form.isFieldTouched(["rows", 1, "node"]), false);
  });
  test(title + " user changes only, deep merge, array replacement and touched errors", () => {
    changes = [];
    render(<Host defaults={{ config: { a: "A", b: "B" }, rows: [1, 2] }}>
      <Item name={["config", "a"]}><input aria-label="A" /></Item>
      <Item name={["config", "b"]}><input aria-label="B" /></Item>
    </Host>);
    const before = form.getFieldsValue(true);
    act(() => {
      form.setFields([{ name: ["config", "a"], errors: ["a"] }, { name: ["config", "b"], errors: ["b"] }]);
      form.setFieldsValue({ config: { a: "changed" }, rows: [3] });
    });
    assert.deepEqual(before, { config: { a: "A", b: "B" }, rows: [1, 2] });
    assert.deepEqual(form.getFieldsValue(true), { config: { a: "changed", b: "B" }, rows: [3] });
    assert.equal(form.isFieldTouched(["config", "a"]), true);
    assert.equal(form.isFieldTouched(["config", "b"]), false);
    assert.deepEqual(form.getFieldError(["config", "a"]), []);
    assert.deepEqual(form.getFieldError(["config", "b"]), ["b"]);
    assert.deepEqual(changes, []);
    type("B", "edited");
    assert.deepEqual(changes, [{ config: { b: "edited" } }]);
    assert.deepEqual(form.getFieldError(["config", "b"]), ["b"]);
  });
  test(title + " clear defaults, hide and remount, preserve literal dotted names and exact request", () => {
    changes = [];
    const defaults = { "param.x": 17, size: 4, feature: true, text: "template", composite: "flag", mode: false };
    const view = (visible: boolean) => <Host defaults={defaults}>
      {visible && <Item name="param.x"><NumberInput aria-label="Size" /></Item>}
      <Item name="text"><input aria-label="Text" /></Item>
      <Item name="composite" normalize={v => v === "" ? undefined : v}><TextInput aria-label="Composite" /></Item>
      <Item name="mode" valuePropName="checked"><input type="checkbox" aria-label="Mode" /></Item>
    </Host>;
    const host = render(view(true));
    const profile = { param_specs: Object.keys(defaults).map(key => ({ key })) } as never;
    const body = () => buildPayload(form.getFieldsValue(true), profile).payload;
    assert.equal(form.getFieldValue("param.x"), 17);
    type("Size", "");
    type("Text", "");
    type("Composite", "");
    act(() => {
      form.setFieldValue("feature", undefined);
      form.setFieldValue("size", -1);
    });
    assert.deepEqual(form.getFieldsValue(true), {
      "param.x": null, text: "", composite: undefined, feature: undefined, size: -1, mode: false,
    });
    assert.deepEqual(body().quick_params, { size: -1, mode: false });
    assert.deepEqual(body().quick_params_unset, ["text"]);
    act(() => form.setFieldValue("param.x", undefined));
    host.rerender(view(false));
    host.rerender(view(true));
    assert.equal((screen.getByLabelText("Size") as HTMLInputElement).value, "");
    type("Size", "0");
    assert.deepEqual(body().quick_params, { "param.x": 0, size: -1, mode: false });
    fireEvent.click(screen.getByLabelText("Mode"));
    assert.equal(form.getFieldValue("mode"), true);
    assert.deepEqual(changes, [{ "param.x": null }, { text: "" }, { composite: undefined }, { "param.x": 0 }, { mode: true }]);
  });
  test(title + " list removal keeps the surviving search and error, replacement retains keys by position", async () => {
    changes = [];
    const rows = [{ node: "a" }, { node: "b" }];
    render(<Host defaults={{ rows }}>
      <List name="rows">{(fields, { remove, add }) => <>
        {fields.map(({ key, name }) => <div key={key}>
          <input aria-label={"search" + name} />
          <Item name={["rows", name, "node"]}>
            <input aria-label={"node" + name} />
          </Item>
          <button type="button" onClick={() => remove(name)}>remove{name}</button>
        </div>)}
        <button type="button" onClick={() => add({ node: "d" })}>add</button>
      </>}</List>
    </Host>);
    type("search0", "drop");
    type("search1", "keep");
    act(() => form.setFields(rows.map(({ node }, i) => ({ name: ["rows", i, "node"], errors: [node + " invalid"] }))));
    await screen.findByText("a invalid");
    await screen.findByText("b invalid");
    click("remove0");
    assert.equal((screen.getByLabelText("search0") as HTMLInputElement).value, "keep");
    assert.deepEqual(form.getFieldError(["rows", 0, "node"]), ["b invalid"]);
    assert.equal(!!screen.queryByText("b invalid"), true);
    assert.equal(!!screen.queryByText("a invalid"), false);
    act(() => form.setFieldsValue({ rows: [{ node: "c" }] }));
    assert.equal((screen.getByLabelText("search0") as HTMLInputElement).value, "keep");
    click("add");
    assert.deepEqual(changes, [{ rows: [{ node: "b" }] }, { rows: [{ node: "c" }, { node: "d" }] }]);
    assert.deepEqual(form.getFieldsValue(true), { rows: [{ node: "c" }, { node: "d" }] });
  });
  test(title + " rule-less server errors survive input and submit until evaluation clears them", async () => {
    changes = [];
    render(<Host defaults={{ served_name: "", name: "" }}>
      <Item label="Outer"><Item name="served_name" noStyle><input aria-label="Served" /></Item></Item>
      <Item name="name" rules={[{ required: true, whitespace: true, message: "required" }]}>
        <input aria-label="Name" />
      </Item>
    </Host>);
    assert.equal(screen.getByText("Outer").hasAttribute("for"), false);
    act(() => form.setFields([{ name: "served_name", errors: ["taken"] }]));
    await screen.findByText("taken");
    type("Served", "next");
    type("Name", " ");
    await act(async () => {
      await assert.rejects(form.validateFields(), error => {
        const failure = error as { errorFields: unknown; values: { name: string }; outOfDate: boolean };
        assert.deepEqual(failure.errorFields, [{ name: ["name"], errors: ["required"], warnings: [] }]);
        assert.equal(failure.outOfDate, false);
        assert.equal(failure.values.name, " ");
        return true;
      });
    });
    type("Name", "valid");
    await act(async () => { await form.validateFields(); });
    assert.deepEqual(form.getFieldError("served_name"), ["taken"]);
    assert.equal(!!screen.queryByText("taken"), true);
    act(() => form.setFields([{ name: "served_name", errors: [] }]));
    assert.deepEqual(form.getFieldError("served_name"), []);
  });
  test(title + " equivalent writes keep selector references, including unmounted fields", () => {
    changes = [];
    const seen: unknown[] = [];
    function Selected() {
      const select = (v: Record<string, unknown>) => [v.engine, v.gpu_indexes];
      const selection = useDeployWatch(select, { form, preserve: true });
      useEffect(() => { if (selection) seen.push(selection); }, [selection]);
      return null;
    }
    render(<Host defaults={{ engine: "vllm", gpu_indexes: [1] }}><Selected /></Host>);
    act(() => form.setFieldsValue({ gpu_indexes: [1], image: "other" }));
    assert.deepEqual(seen, [["vllm", [1]]]);
    act(() => form.setFieldsValue({ gpu_indexes: [0] }));
    assert.deepEqual(seen, [["vllm", [1]], ["vllm", [0]]]);
  });
  test(title + " edit link scrolls and highlights, evaluation defers while typing", () => {
    changes = [];
    const query = deploymentQuery("?edit=9&focus=tp");
    function Composite() { return <input aria-label="Composite" />; }
    function Edit() {
      useDeployEditMode({
        form: form as never, formValues: {}, nodes: [], ready: true, focus: ["composite", ...query.queryFocus],
        opened: { mode: "edit", id: query.queryEditID! }, onSaved: () => {},
      });
      return null;
    }
    const scrolled: HTMLElement[] = [];
    const original = HTMLElement.prototype.scrollIntoView;
    HTMLElement.prototype.scrollIntoView = function () { scrolled.push(this); };
    try {
      render(<MemoryRouter><Host defaults={{ tp: "8" }}>
        <Item name="tp"><TextInput aria-label="TP" /></Item>
        <Item name="composite"><Composite /></Item>
        <Edit />
      </Host></MemoryRouter>);
      const input = screen.getByLabelText("TP");
      const row = input.closest("[data-form-field]");
      assert.equal(input.id, "tp");
      assert.equal(scrolled.at(-1) === input || scrolled.at(-1) === row, true);
      assert.equal(row?.classList.contains("deploy-edit-highlight"), true);
      {
        const composite = screen.getByLabelText("Composite").closest("[data-form-field]");
        assert.equal(scrolled[0] === composite, true);
        assert.equal(composite?.classList.contains("deploy-edit-highlight"), true);
      }
      act(() => input.focus());
      type("TP", "");
      const apply = () => applyEvaluateFormValues(form, { form_values: { tp: "4" } } as never, [], name =>
        form.isFieldEditing(name));
      act(() => { assert.deepEqual(apply(), ["tp"]); });
      assert.equal(form.getFieldValue("tp"), "");
      act(() => input.blur());
      act(() => { assert.deepEqual(apply(), []); });
      assert.equal(form.getFieldValue("tp"), "4");
      assert.deepEqual(changes, [{ tp: "" }]);
    } finally {
      HTMLElement.prototype.scrollIntoView = original;
    }
  });
}
test("first render, selector equality, explicit clear and nested replacement do not retrigger evaluation", () => {
  const form = createDeployForm({ engine: "vllm", config: { a: 1, b: 2 } });
  const drafts: unknown[] = [];
  const selected: unknown[] = [];
  function Watch() {
    const draft = useDeployWatch([], { form, preserve: true });
    const watched = useDeployWatch(values => [values.engine, values.config], form);
    useEffect(() => { drafts.push(draft); }, [draft]);
    useEffect(() => { selected.push(watched); }, [watched]);
    return null;
  }
  const host = render(<Watch />);
  assert.deepEqual(drafts, [{ engine: "vllm", config: { a: 1, b: 2 } }]);
  act(() => form.setFieldsValue({ config: { b: 2, a: 1 } }));
  host.rerender(<Watch />);
  assert.equal(drafts.length, 1);
  act(() => form.setFieldValue("name", "edit"));
  assert.equal(drafts.length, 2);
  assert.equal(selected.length, 1);
  act(() => form.setFieldValue(["config", "a"], undefined));
  assert.deepEqual(selected, [["vllm", { a: 1, b: 2 }], ["vllm", { a: undefined, b: 2 }]]);
  assert.equal(drafts.length, 3);
});
test("two nested lists change absolute paths, keep explicit clears and never serialize row keys", () => {
  const units = [{ followers: [{ gpu: 1 }, { gpu: 2 }] }, { followers: [{ gpu: 3 }] }];
  const form = createDeployForm({ pd: { units } });
  const changes: unknown[] = [];
  render(<DeployForm form={form} onValuesChange={patch => changes.push(patch)}>
    <DeployList name={["pd", "units"]}>{(outer, actions) => <>
      <button onClick={() => actions.remove(0)}>drop unit</button>
      {outer.map(unit => <DeployList key={unit.key} name={["pd", "units", unit.name, "followers"]}>
        {(inner, followers) => <>
          <button onClick={() => followers.remove(0)}>drop follower{unit.name}</button>
          {inner.map(row => <DeployField key={row.key} name={["pd", "units", unit.name, "followers", row.name, "gpu"]}>
            <NumberInput aria-label={"gpu" + unit.name + row.name} />
          </DeployField>)}
        </>}
      </DeployList>)}
    </>}</DeployList>
  </DeployForm>);
  type("gpu01", "");
  assert.deepEqual(changes, [{ pd: { units: [{ followers: [, { gpu: null }] }] } }]);
  click("drop follower0");
  assert.deepEqual(form.getFieldValue(["pd", "units", 0]), { followers: [{ gpu: null }] });
  click("drop unit");
  assert.deepEqual(form.getFieldsValue(true), { pd: { units: [{ followers: [{ gpu: 3 }] }] } });
  act(() => form.setFieldsValue({ pd: { units: [{ followers: [{ gpu: 0 }, { gpu: null }] }] } }));
  assert.equal((screen.getByLabelText("gpu00") as HTMLInputElement).value, "0");
  assert.deepEqual(form.getFieldsValue(true), { pd: { units: [{ followers: [{ gpu: 0 }, { gpu: null }] }] } });
  assert.equal(changes.length, 3);
});
test("hidden and absent errors go to the page, a noStyle child reports below its group", () => {
  const form = createDeployForm();
  const view = (hidden: boolean) => <DeployForm form={form}>
    <DeployField label="Group" extra="Hint">
      <DeployField noStyle name="engine" hidden={hidden} initialValue="vllm">
        <input aria-label="engine" />
      </DeployField>
    </DeployField>
  </DeployForm>;
  const host = render(view(true));
  assert.equal(form.getFieldValue("engine"), "vllm");
  assert.equal(form.isFieldTouched("engine"), false);
  const page = ["engine", "unknown"].filter(name => !form.getFieldInstance(name));
  assert.deepEqual(page, ["engine", "unknown"]);
  host.rerender(view(false));
  assert.equal(!!form.getFieldInstance("engine"), true);
  act(() => form.setFields([{ name: "engine", errors: ["unsupported"] }]));
  assert.equal(screen.getByRole("alert").textContent, "unsupported");
  assert.equal(!!screen.getByText("Hint"), true);
  assert.equal(screen.getByLabelText("engine").getAttribute("aria-describedby"), screen.getByRole("alert").id);
  host.rerender(view(true));
  assert.equal(!!screen.queryByRole("alert"), false);
  assert.deepEqual(form.getFieldError("engine"), ["unsupported"]);
  host.rerender(view(false));
  assert.equal(screen.getByRole("alert").textContent, "unsupported");
  act(() => form.setFieldValue("engine", undefined));
  host.rerender(view(true));
  host.rerender(view(false));
  assert.equal(form.getFieldValue("engine"), undefined);
  assert.equal((screen.getByLabelText("engine") as HTMLInputElement).value, "");
});
test("pattern, bounds, async validator, stale validation and focus", async () => {
  const form = createDeployForm({ count: 1, key: "!" });
  let finish!: () => void;
  const pending = new Promise<void>(resolve => { finish = resolve; });
  render(<DeployForm form={form}>
    <DeployField name="count" label="Count" rules={[{ min: 2, max: 4, message: "range" }]}>
      <NumberInput />
    </DeployField>
    <DeployField name="key" label="Key" rules={[
      { pattern: /^[a-z]+$/, message: "format" },
      { validator: async (_, value) => {
        if (value === "pending") await pending;
        if (value === "bad" || value === "pending") throw new Error("rejected");
      } },
    ]}><input /></DeployField>
  </DeployForm>);
  await act(async () => { await assert.rejects(form.validateFields()); });
  assert.equal(document.activeElement === screen.getByLabelText("Count"), true);
  assert.deepEqual(form.getFieldError("count"), ["range"]);
  assert.deepEqual(form.getFieldError("key"), ["format"]);
  act(() => form.setFieldsValue({ count: 5, key: "bad" }));
  await act(async () => { await assert.rejects(form.validateFields()); });
  assert.deepEqual(form.getFieldError("count"), ["range"]);
  assert.deepEqual(form.getFieldError("key"), ["rejected"]);
  act(() => form.setFieldsValue({ count: 4, key: "pending" }));
  await act(async () => {
    const stale = form.validateFields();
    form.setFieldValue("key", "ok");
    await form.validateFields();
    finish();
    await assert.rejects(stale, { outOfDate: true });
  });
  assert.deepEqual(form.getFieldError("key"), []);
});
for (const language of ["zh", "en"] as const) {
  test(language + " open select defers evaluation; lock closes it and blocks switch, radio, select and list action", async () => {
    const { i18n: localized } = await createI18n(["deploy"], language);
    const label = localized.t("deploy:workbench.triStateAuto");
    const user = userEvent.setup();
    const form = createDeployForm({ source: "a", enabled: false, manual: false, rows: [] });
    const changes: unknown[] = [];
    const view = (locked: boolean) => <DeployForm form={form} disabled={locked} onValuesChange={v => changes.push(v)}>
      <DeployField name="source" getValueProps={value => ({ value })}>
        <OptionSelect aria-label={label} options={[{ value: "a", label: "A" }, { value: "b", label: "B" }]} />
      </DeployField>
      <DeployField name="enabled" valuePropName="checked"><input type="checkbox" role="switch" /></DeployField>
      <DeployField name="manual" valuePropName="checked"><input type="radio" /></DeployField>
      <DeployList name="rows">{(_, actions) => <button disabled={locked} onClick={() => actions.add("new")}>add</button>}</DeployList>
    </DeployForm>;
    const host = render(view(false));
    const trigger = screen.getByRole("combobox", { name: label });
    if (language === "zh") await user.click(trigger);
    else {
      act(() => trigger.focus());
      await user.keyboard("{ArrowDown}");
    }
    await waitFor(() => assert.equal(trigger.getAttribute("aria-expanded"), "true"));
    act(() => trigger.blur());
    assert.equal(!!form.getFieldInstance("source")?.contains(document.activeElement), false);
    act(() => {
      assert.deepEqual(applyEvaluateFormValues(form, { form_values: { source: "b" } } as never,
        [], form.isFieldEditing), ["source"]);
    });
    host.rerender(view(true));
    assert.equal(trigger.getAttribute("aria-expanded"), "false");
    for (const role of ["switch", "radio", "combobox", "button"]) {
      const control = screen.getByRole(role);
      assert.equal(control.matches(":disabled") || control.getAttribute("aria-disabled") === "true", true, role);
      await user.click(control);
    }
    assert.deepEqual(changes, []);
    assert.deepEqual(form.getFieldsValue(true), { source: "a", enabled: false, manual: false, rows: [] });
    host.rerender(view(false));
    assert.equal(trigger.getAttribute("aria-expanded"), "false");
    click("add");
    assert.deepEqual(changes, [{ rows: ["new"] }]);
  });
}
test("initially locked switch, radio, select and action cannot edit the draft", async () => {
  const user = userEvent.setup();
  const changes: unknown[] = [];
  const { useDisabled } = await import("../src/ui-kit/DisabledScope.tsx");
  function Add() {
    return <button disabled={useDisabled()} onClick={() => changes.push("add")}>add</button>;
  }
  render(<DeployForm form={createDeployForm()} disabled onValuesChange={patch => changes.push(patch)}>
    <DeployField name="enabled" valuePropName="checked"><input type="checkbox" role="switch" /></DeployField>
    <DeployField name="manual" valuePropName="checked"><input type="radio" aria-label="Manual" /></DeployField>
    <DeployField name="source"><OptionSelect aria-label="Source" options={[{ value: "a", label: "A" }]} /></DeployField>
    <Add />
  </DeployForm>);
  for (const role of ["switch", "radio", "combobox", "button"]) {
    const control = screen.getByRole(role);
    assert.equal(control.matches(":disabled"), true, role);
    await user.click(control);
  }
  assert.deepEqual(changes, []);
  assert.equal(!!screen.queryByRole("listbox"), false);
});
const { HelpTip } = await import("../src/ui-kit/HelpTip.tsx");
const { Switch: ZeronSwitch } = await import("../src/components/ui/switch.tsx");
const { RadioGroup, RadioItem } = await import("../src/components/ui/radio-group.tsx");
for (const language of ["zh", "en"] as const) {
  test(language + " inline grouped paths keep errors, current rules and first focus across host renders", async () => {
    const form = createDeployForm();
    const later = <DeployField name="later" rules={[{ required: true, message: "later" }]}><input /></DeployField>;
    const view = (message: string) => <DeployForm form={form}>
      <DeployField label="Group">
        <DeployField noStyle name={["a", "b"]} rules={[{ required: true, message }]} initialValue={[]}>
          <input aria-label="first" />
        </DeployField>
      </DeployField>
      {later}
    </DeployForm>;
    const host = render(view("old"));
    act(() => form.setFields([{ name: ["a", "b"], errors: ["server"] }]));
    let notifications = 0;
    const unsubscribe = form.subscribe(() => { notifications++; });
    const message = language === "zh" ? "必填" : "required";
    host.rerender(view(message));
    unsubscribe();
    assert.equal(screen.getByRole("alert").textContent, "server");
    await act(async () => { await assert.rejects(form.validateFields()); });
    assert.deepEqual(form.getFieldError(["a", "b"]), [message]);
    assert.equal(document.activeElement === screen.getByLabelText("first"), true);
    assert.equal(notifications, 0);
    assert.equal(screen.getByText("Group").hasAttribute("for"), false);
  });

  test(language + " validation skips label help and disabled controls and scrolls the noStyle input", async () => {
    const { i18n } = await createI18n(["deploy"], language);
    const form = createDeployForm();
    const rules = [{ required: true, message: "missing" }];
    function Editor(props: React.InputHTMLAttributes<HTMLInputElement>) {
      return <><button disabled>disabled</button><input {...props} value={props.value ?? ""} /></>;
    }
    render(<DeployForm form={form}>
      <DeployField name="first" label={<>{i18n.t("deploy:workbench.triStateAuto")}<HelpTip content="hint" /></>} rules={rules}>
        <Editor aria-label="first" />
      </DeployField>
      <DeployField label="Group"><DeployField noStyle name="second" rules={rules}>
        <Editor aria-label="second" />
      </DeployField></DeployField>
    </DeployForm>);
    const second = screen.getByLabelText("second");
    let scrolled = false;
    second.scrollIntoView = options => { scrolled = typeof options === "object" && options.block === "center"; };
    await act(async () => { await assert.rejects(form.validateFields()); });
    assert.equal(document.activeElement === screen.getByLabelText("first"), true);
    act(() => form.setFieldValue("first", "ok"));
    await act(async () => { await assert.rejects(form.validateFields()); });
    assert.equal(scrolled, true);
    assert.equal(document.activeElement === second, true);
  });
}

test("Zeron switch and radio value callbacks edit only while unlocked", async () => {
  const user = userEvent.setup();
  const form = createDeployForm();
  const changes: unknown[] = [];
  const callbacks: unknown[] = [];
  const view = (disabled: boolean) => <DeployForm form={form} disabled={disabled} onValuesChange={v => changes.push(v)}>
    <DeployField name="enabled" valuePropName="checked">
      <ZeronSwitch label="Enabled" onCheckedChange={v => callbacks.push(v)} />
    </DeployField>
    <DeployField name="mode"><RadioGroup onValueChange={v => callbacks.push(v)}>
      <RadioItem index={0} label="Auto" value="auto" />
      <RadioItem index={1} label="Manual" value="manual" />
    </RadioGroup></DeployField>
  </DeployForm>;
  const host = render(view(false));
  screen.getByRole("switch").closest<HTMLElement>('[data-slot="switch"]')!.setPointerCapture = () => {};
  await user.click(screen.getByRole("switch"));
  await user.click(screen.getByRole("radio", { name: "Manual" }));
  assert.deepEqual(form.getFieldsValue(true), { enabled: true, mode: "manual" });
  host.rerender(view(true));
  await user.click(screen.getByRole("switch"));
  await user.click(screen.getByRole("radio", { name: "Auto" }));
  assert.deepEqual(form.getFieldsValue(true), { enabled: true, mode: "manual" });
  assert.deepEqual(changes, [{ enabled: true }, { mode: "manual" }]);
  assert.deepEqual(callbacks, [true, "manual"]);
  host.rerender(view(false));
  act(() => form.setFieldsValue({ enabled: undefined, mode: undefined }));
  assert.equal(screen.getByRole("switch").getAttribute("aria-checked"), "false");
  assert.equal(screen.getByRole("radio", { name: "Manual" }).getAttribute("aria-checked"), "false");
  act(() => form.setFieldsValue({ enabled: false, mode: "auto" }));
  await user.click(screen.getByRole("switch"));
  await user.click(screen.getByRole("radio", { name: "Manual" }));
  assert.deepEqual(form.getFieldsValue(true), { enabled: true, mode: "manual" });
  assert.deepEqual(callbacks, [true, "manual", true, "manual"]);
});

test("Zeron switch and radios reflect late values and clears without editing the draft", () => {
  const form = createDeployForm();
  const changes: unknown[] = [];
  render(<DeployForm form={form} onValuesChange={v => changes.push(v)}>
    <DeployField name="enabled" valuePropName="checked"><ZeronSwitch label="Enabled" /></DeployField>
    <DeployField name="mode"><RadioGroup><RadioItem index={0} label="Manual" value="manual" /></RadioGroup></DeployField>
  </DeployForm>);
  const checked = () => ["switch", "radio"].map(role => screen.getByRole(role).getAttribute("aria-checked"));
  assert.deepEqual(form.getFieldsValue(true), {});
  assert.deepEqual(checked(), ["false", "false"]);
  act(() => form.setFieldsValue({ enabled: true, mode: "manual" }));
  assert.deepEqual(checked(), ["true", "true"]);
  act(() => form.setFieldsValue({ enabled: undefined, mode: null }));
  assert.deepEqual(checked(), ["false", "false"]);
  assert.deepEqual(form.getFieldsValue(true), { enabled: undefined, mode: null });
  assert.deepEqual(changes, []);
});

for (const Control of [ZeronInput, Textarea]) {
  test(Control.displayName + " clears in place when evaluation drops a template field", () => {
    const form = createDeployForm({ text: "template" });
    render(<DeployForm form={form}><DeployField name="text"><Control aria-label="text" /></DeployField></DeployForm>);
    const input = screen.getByRole("textbox") as HTMLInputElement;
    assert.equal(input.value, "template");
    act(() => { applyEvaluateFormValues(form, { form_values: {} } as never, ["text"]); });
    assert.equal(form.getFieldValue("text"), undefined);
    assert.equal(input.value, "");
    type("text", "edited");
    assert.equal(form.getFieldValue("text"), "edited");
    act(() => form.setFieldValue("text", null));
    assert.equal(input.value, "");
    assert.equal(form.getFieldValue("text"), null);
  });
}

test("a dictionary-required field can display an external error without adding a validation rule", async () => {
  const form = createDeployForm();
  render(<DeployForm form={form}>
    <DeployField name="tp" label="TP" required validateStatus="error" help="Unavailable">
      <ZeronInput />
    </DeployField>
  </DeployForm>);
  const input = screen.getByRole("textbox");
  assert.equal(input.getAttribute("aria-required"), "true");
  assert.equal(input.getAttribute("aria-invalid"), "true");
  assert.equal(document.getElementById(input.getAttribute("aria-describedby")!)?.textContent, "Unavailable");
  assert.deepEqual(await form.validateFields(), {});
});

test("a group label leaves nested choices independently named", () => {
  render(<DeployForm form={createDeployForm()}><DeployField label="Mounts">
    <OptionSelect aria-label="Source" options={[]} value="" onChange={() => {}} />
  </DeployField></DeployForm>);
  assert.ok(Boolean(screen.getByRole("combobox", { name: "Source" })));
});
