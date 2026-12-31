import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { optionSamples } from "./browser/gallery/optionSamples.mjs";
import { changedUsage, componentUsage } from "../../scripts/ui_component_usage.mjs";

type Site = { component: string; file: string; line: number; props: string[]; content: string; option: boolean; forwarded: boolean };

const gallery = readFileSync(new URL("./browser/gallery/options.tsx", import.meta.url), "utf8");
const ids = new Set([...gallery.matchAll(/<Sample\s+(?=[^>]*\bopen(?:\s|>))[^>]*\bid="([^"]+)"/g)].map(match => match[1]));

function checkSamples(sites: Site[], registry: Record<string, string>) {
  const needed = new Set<string>();
  for (const site of sites) {
    if (!site.option || site.forwarded || site.content === "text") continue;
    const key = `${site.file.replace(/^ui\/src\//, "")} ${site.component}`;
    needed.add(key);
  }
  const problems = [];
  for (const key of needed) {
    const entry = registry[key];
    if (!entry || !ids.has(entry)) {
      problems.push(`${key}: add an open sample in gallery/options.tsx and register its id in gallery/optionSamples.mjs`);
    }
  }
  for (const key of Object.keys(registry)) {
    if (!needed.has(key)) problems.push(`${key}: remove stale sample registration`);
  }
  if (problems.length) throw new Error(problems.join("\n"));
}

const file = "ui/src/Example.tsx";
const code = `import { SelectItem as Row } from "@/ui-kit/Select";
import { OptionSelect } from "@/ui-kit/OptionSelect";
import { MultiSelect } from "@/ui-kit/MultiSelect";
import { SuggestInput } from "@/ui-kit/SuggestInput";
import Picker from "@/nodes/NodePicker";
import Records from "@/pages/InstanceRecordPicker";
declare const dynamic: unknown;
const label = <span>long<b /></span>;
function render(): React.ReactNode { return label; }
const options = ["a"].map(value => ({ value, label: render() }));
declare const dynamicLabel: React.ReactNode; const page = <>
  <Row value="one" disabled>{t("key")}</Row>
  <Row value="two">{render()}</Row>
  <Row value="three">{dynamic}</Row>
  <OptionSelect options={options} />
  <SuggestInput options={[{ label: "group", options: [{ value: "a", label }] }]} />
  <MultiSelect options={[{ value: "b", label: "text", detail: <b /> }]} />
  <Picker value="one" />
  <Records choices={[{ id: "1", text: "a", content: label }]} />
  <OptionSelect {...{ options: [{ value: "a", label }] }} />
  <MultiSelect options={[{ value: "b", label: "plain" }]} />
  <Picker {...{ value: "two" }} />
  <Row value="four">{dynamicLabel ?? "fallback"}</Row>
</>;`;
const wrappers = "ui/src/ui-kit/ExampleRows.tsx";
const rows = `import { SelectItem } from "@/ui-kit/Select";
import { MenuItem } from "@/components/ui/menu-item";
declare const local: { label: React.ReactNode };
const rich = <span><b>nested</b></span>;
const label = rich;
const plain = <span title="help">{"value" as string}</span>;
const page = (children: React.ReactNode, item: { label: React.ReactNode, value: string }) => <>
  <SelectItem>{children}</SelectItem>
  <SelectItem>{item.label ?? item.value}</SelectItem>
  <SelectItem>{plain}</SelectItem>
  <SelectItem><span>{t("name")}</span></SelectItem>
  <SelectItem>{rich}</SelectItem>
  <SelectItem><span>{item.value}<b /></span></SelectItem>
  <MenuItem label="name" />
  <MenuItem label="name" leading={rich} />
  <SelectItem><span>one</span><span>two</span></SelectItem>
  <SelectItem>{label}</SelectItem>
  <SelectItem>{local.label}</SelectItem>
</>;`;
const business = "ui/src/pages/BusinessRows.tsx";
const sites: Site[] = componentUsage({ [file]: code, [wrappers]: rows, [business]: `
  import { SelectItem } from "@/ui-kit/Select";
  import { OptionSelect } from "@/ui-kit/OptionSelect";
  function Example({ children, label }: { children: React.ReactNode, label: React.ReactNode }) {
    return <>
      <SelectItem>{children}</SelectItem>
      <SelectItem>{label}</SelectItem>
      <SelectItem>{tDeploy("value")}</SelectItem>
      <SelectItem><span>{tNodes("value")}</span></SelectItem>
    </>;
  }
  type Props = { options: { value: string, label: React.ReactNode }[] };
  function Forward({ options }: Props) { return <OptionSelect options={options} />; }
  function ForwardProps(props: Props) { return <OptionSelect options={props.options} />; }
` });
const example = sites.filter(site => site.file === file);

test("JSX aliases, translations, unknown values and nested option fields retain their shape", () => {
  assert.deepEqual(example.slice().sort((a, b) => a.line - b.line).map(site =>
    [site.component, site.line, site.content, ...site.props]), [
    ["SelectItem", 12, "text", "value", "disabled"],
    ["SelectItem", 13, "rich", "value"],
    ["SelectItem", 14, "unknown", "value"],
    ["OptionSelect", 15, "rich", "options"],
    ["SuggestInput", 16, "rich", "options"],
    ["MultiSelect", 17, "rich", "options"],
    ["NodePicker", 18, "unknown", "value"],
    ["InstanceRecordPicker", 19, "rich", "choices"],
    ["OptionSelect", 20, "rich", "options"],
    ["MultiSelect", 21, "text", "options"],
    ["NodePicker", 22, "unknown", "value"],
    ["SelectItem", 23, "unknown", "value"],
  ]);
});

test("changed files show their own uses and shared changes reach callers through wrappers", () => {
  const affected: Site[] = changedUsage(sites, ["ui/src/components/ui/select.tsx"]);
  assert.deepEqual(affected.filter(site => site.file === file).map(site => site.component),
    ["OptionSelect", "OptionSelect", "SelectItem", "SelectItem", "SelectItem", "SelectItem"]);
  assert.deepEqual(changedUsage(sites, [file]), example);
});

test("new rich and unknown option sites, missing ids and obsolete registrations fail", () => {
  for (const site of example.filter(site => site.option && site.content !== "text")) {
    assert.throws(() => checkSamples([site], {}), new RegExp(`Example.tsx ${site.component}: add an open sample`));
  }
  const key = "Example.tsx SelectItem";
  assert.throws(() => checkSamples(example, { [key]: "missing" }), /Example.tsx SelectItem: add an open sample/);
  assert.throws(() => checkSamples([], { [key]: "options/model" }), /remove stale sample registration/);
});

const wrapped = sites.filter(site => site.file === wrappers).sort((a, b) => a.line - b.line);

test("one wrapper around text stays text and nested JSX stays rich", () => {
  assert.deepEqual(wrapped.slice(2, 8).map(site => site.content), ["text", "text", "rich", "rich", "text", "text"]);
});

test("kit forwarding needs no sample but composed rows do", () => {
  checkSamples(wrapped.slice(0, 2), {});
  assert.throws(() => checkSamples(wrapped.slice(4, 5), {}), /SelectItem: add an open sample/);
});

test("menu and node picker calls stay searchable without a rich label slot", () => {
  assert.deepEqual(sites.filter(site => [file, wrappers].includes(site.file) && ["MenuItem", "NodePicker"].includes(site.component))
    .map(site => site.option), [false, false, false, false]);
});

test("business wrappers forward props and translated labels stay text", () => {
  const businessRows = sites.filter(site => site.file === business && site.component === "SelectItem");
  assert.deepEqual(businessRows.slice(2).map(site => site.content), ["text", "text"]);
  checkSamples(businessRows.slice(0, 2), {});
});

test("business wrappers pass option arrays through unchanged", () => {
  const calls = sites.filter(site => site.file === business && site.component === "OptionSelect");
  assert.equal(calls.length, 2);
  checkSamples(calls, {});
});

test("two text wrappers are still two elements", () => {
  assert.equal(wrapped[8].content, "rich");
});

test("a local JSX label in a kit component is not a forwarded prop", () => {
  for (const site of wrapped.slice(9)) assert.throws(() => checkSamples([site], {}), /SelectItem: add an open sample/);
});

test("one open sample covers repeated uses in one file", () => {
  const key = "ui-kit/ExampleRows.tsx SelectItem";
  const pair = wrapped.slice(4, 6);
  checkSamples(pair, { [key]: "options/feature" });
});

test("each rich or unknown option site has a gallery sample", () => {
  checkSamples(sites.filter(site => ![file, wrappers, business].includes(site.file)), optionSamples);
});
