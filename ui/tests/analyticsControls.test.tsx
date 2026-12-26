import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React, { useState } from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n } from "./helpers/dom.ts";

// The two controls the analytics and scheduling pages share: the field that
// picks one value from a list narrowed by typing, and the statistics table.

const { i18n, locale } = await createI18n(["analytics"]);
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { sortColumn } = await import("./helpers/sortColumn.ts");
const { DisabledScope } = await import("../src/ui-kit/DisabledScope.tsx");
const { default: SearchSelect } = await import("../src/ui-kit/SearchSelect.tsx");
const { default: StatsTable } = await import("../src/pages/analytics/StatsTable.tsx");
const picker = locale.common.picker, words = locale.common.resourceTable;

afterEach(cleanup);

const OPTIONS = [{ value: "1", label: "alpha" }, { value: "2", label: "beta" }, { value: "3", label: "gamma" }];

function mountSelect(start?: string, props: Partial<React.ComponentProps<typeof SearchSelect>> = {}) {
  const changes: (string | undefined)[] = [];
  let lock: (locked: boolean) => void = () => {};
  function Host() {
    const [value, setValue] = useState(start);
    const [locked, setLocked] = useState(false);
    lock = setLocked;
    return <DisabledScope disabled={locked}><SearchSelect aria-label="pick" placeholder="any" clearable options={OPTIONS} value={value} onChange={(next) => { changes.push(next); setValue(next); }} {...props} /></DisabledScope>;
  }
  render(<I18nextProvider i18n={i18n}><Host /><button type="button">elsewhere</button></I18nextProvider>);
  return { user: userEvent.setup(), changes, field: screen.getByRole("combobox", { name: "pick" }) as HTMLInputElement, lock: (locked: boolean) => React.act(async () => lock(locked)) };
}
const offered = () => screen.queryAllByRole("option").map((option) => option.textContent);

test("typing narrows the list and Enter picks; emptying the text to type again is no choice", async () => {
  const { user, changes, field } = mountSelect("1");
  assert.equal(field.value, "alpha");
  await user.click(field);
  await waitFor(() => assert.deepEqual(offered(), ["alpha", "beta", "gamma"], "opening offers every option, not only the chosen one"));
  // The chosen name is selected, so typing replaces it.
  await user.keyboard("{Backspace}");
  assert.equal(field.value, "", "the text can be emptied");
  assert.deepEqual(changes, [], "the emptied text asks for nothing");
  await user.keyboard("GAM");
  await waitFor(() => assert.deepEqual(offered(), ["gamma"]));
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(changes, ["3"]));
  assert.equal(field.value, "gamma");
});

test("Escape and leaving drop what was typed and keep the choice; Escape on the closed field clears nothing", async () => {
  const { user, changes, field } = mountSelect("2");
  await user.click(field);
  await user.keyboard("zzz");
  await screen.findByText(locale.common.dataTable.empty);
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(field.value, "beta"));
  await user.keyboard("{Escape}");
  assert.equal(field.value, "beta");
  await user.click(field);
  await user.keyboard("al");
  await user.click(screen.getByText("elsewhere"));
  await waitFor(() => assert.equal(field.value, "beta"));
  assert.deepEqual(changes, []);
});

test("opened by its arrow or by a key, the shown choice is replaced by what is typed", async () => {
  const { user, field } = mountSelect("2");
  await user.click(screen.getByRole("button", { name: picker.open }));
  await waitFor(() => assert.equal(offered().length, 3));
  await waitFor(() => assert.ok(document.activeElement === field));
  await user.keyboard("alp");
  await waitFor(() => assert.deepEqual([field.value, offered()], ["alp", ["alpha"]]));
  await user.keyboard("{Escape}");
  await waitFor(() => assert.equal(field.value, "beta"));
  field.setSelectionRange(4, 4);
  await user.keyboard("{Enter}gam");
  await waitFor(() => assert.deepEqual([field.value, offered()], ["gam", ["gamma"]]));
});

test("a search the server answers is told once per text, and is dropped when a choice is made or the field is locked", async () => {
  const searches: string[] = [];
  const { user, changes, lock } = mountSelect("2", { onSearch: (text) => { searches.push(text); } });
  await user.click(screen.getByRole("combobox", { name: "pick" }));
  await user.keyboard("a");
  assert.equal(offered().length, 3, "the options are the server's answer, not narrowed here");
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(changes, ["1"]));
  assert.deepEqual(searches, ["a", ""]);
  await user.click(screen.getByRole("combobox", { name: "pick" }));
  await user.keyboard("z");
  await lock(true);
  assert.deepEqual(searches, ["a", "", "z", ""]);
});

test("Enter with nothing to pick does not submit the form around the field", async () => {
  let submitted = 0;
  render(<I18nextProvider i18n={i18n}><form onSubmit={(event) => { event.preventDefault(); submitted += 1; }}>
    <SearchSelect aria-label="pick" options={OPTIONS} onChange={() => {}} /><button type="submit">send</button>
  </form></I18nextProvider>);
  const user = userEvent.setup();
  await user.click(screen.getByRole("combobox", { name: "pick" }));
  await user.keyboard("zzz{Enter}");
  assert.equal(submitted, 0);
});

test("the choice is cleared by the button, with the keyboard too, and only where it may be empty", async () => {
  const { user, changes, field } = mountSelect("2");
  field.focus();
  await user.tab();
  assert.ok(document.activeElement === screen.getByRole("button", { name: picker.clear }));
  await user.keyboard("{Enter}");
  await waitFor(() => assert.deepEqual(changes, [undefined]));
  assert.equal(field.value, "");
  assert.ok(!screen.queryByRole("button", { name: picker.clear }), "nothing left to clear");
  cleanup();
  mountSelect("2", { clearable: false });
  assert.ok(!screen.queryByRole("button", { name: picker.clear }));
});

test("locking the field closes its open list, which stays closed when it is unlocked", async () => {
  const { user, field, lock } = mountSelect("2");
  await user.click(field);
  await user.keyboard("al");
  await waitFor(() => assert.deepEqual(offered(), ["alpha"]));
  await lock(true);
  await waitFor(() => assert.deepEqual(offered(), []));
  assert.equal(field.disabled, true);
  assert.equal(field.value, "beta");
  await lock(false);
  assert.deepEqual(offered(), []);
  assert.equal(field.disabled, false);
});

type Line = { id: string; name: string; n: number; children?: Line[] };
const COLUMNS = [
  { key: "name", title: "Name", render: (row: Line) => row.name },
  { key: "n", title: "Count", compare: (a: Line, b: Line) => a.n - b.n, render: (row: Line) => String(row.n) },
];
const table = (rows: Line[]) => <I18nextProvider i18n={i18n}><StatsTable<Line> label="stats" columns={COLUMNS} rows={rows} rowKey={(row) => row.id} childrenOf={(row) => row.children} sortBy="n" minWidth={600} totals={["Total", String(rows.length)]} /></I18nextProvider>;
const names = () => [...document.querySelectorAll("tbody tr[data-row-key]")].map((row) => row.querySelector("td")!.textContent);

test("the table starts by its largest figure, says so, sorts the rows beneath a row too and can go back to the given order", async () => {
  const user = userEvent.setup();
  render(table([{ id: "a", name: "a", n: 1 }, { id: "b", name: "b", n: 3, children: [{ id: "b1", name: "b1", n: 1 }, { id: "b2", name: "b2", n: 2 }] }, { id: "c", name: "c", n: 2 }]));
  assert.deepEqual(names(), ["b", "c", "a"]);
  assert.equal(screen.getByRole("columnheader", { name: "Count" }).getAttribute("aria-sort"), "descending");
  const row = document.querySelector('[data-row-key="b"]') as HTMLElement;
  await user.click(within(row).getByRole("button", { name: words.expandRow }));
  assert.deepEqual(names(), ["b", "b2", "b1", "c", "a"]);
  await sortColumn("Count", "Ascending");
  await waitFor(() => assert.deepEqual(names(), ["a", "c", "b", "b1", "b2"]));
  await sortColumn("Count", "Clear sorting");
  await waitFor(() => assert.deepEqual(names(), ["a", "b", "b1", "b2", "c"]));
  await user.click(within(document.querySelector('[data-row-key="b"]') as HTMLElement).getByRole("button", { name: words.collapseRow }));
  assert.deepEqual(names(), ["a", "b", "c"]);
});

test("past 50 rows the table pages, a new order starts from the first page and a shorter answer never leaves an empty one", async () => {
  const user = userEvent.setup();
  const rows = Array.from({ length: 120 }, (_, i) => ({ id: `r${i}`, name: `r${i}`, n: i }));
  const view = render(table(rows.slice(0, 50)));
  assert.ok(!screen.queryByRole("navigation"), "50 rows need no pager");
  view.rerender(table(rows));
  assert.equal(names().length, 50);
  await user.click(screen.getByRole("button", { name: words.lastPage }));
  assert.deepEqual([names().length, names()[0]], [20, "r19"]);
  assert.equal(document.querySelector("tfoot")!.textContent, "Total120", "the totals stay under every page");
  // Polling the same rows again stays on the page.
  view.rerender(table([...rows]));
  assert.equal(names()[0], "r19");
  view.rerender(table(rows.slice(0, 60)));
  assert.deepEqual([names().length, names()[0]], [10, "r9"]);
  await sortColumn("Count", "Ascending");
  await waitFor(() => assert.deepEqual([names().length, names()[0]], [50, "r0"]));
});

test("choosing the current search result ends the search without changing the value", async () => {
  const { user, changes, field } = mountSelect("1");
  await user.click(field);
  await user.keyboard("alp");
  await user.click(await screen.findByRole("option", { name: "alpha" }));
  await waitFor(() => assert.equal(field.getAttribute("aria-expanded"), "false"));
  assert.equal(field.value, "alpha");
  assert.deepEqual(changes, []);
});

test("composition Enter leaves the search open until ordinary Enter picks the first match", async () => {
  const { user, changes, field } = mountSelect();
  await user.type(field, "a");
  for (const ime of [{ isComposing: true }, { keyCode: 229 }]) {
    fireEvent.keyDown(field, { key: "Enter", ...ime });
    assert.deepEqual(changes, []);
    assert.equal(field.getAttribute("aria-expanded"), "true");
  }
  await user.keyboard("{Enter}");
  assert.deepEqual(changes, ["1"]);
});

test("clicking clear returns focus so typing searches again immediately", async () => {
  const { user, field, changes } = mountSelect("2");
  await user.click(screen.getByRole("button", { name: picker.clear }));
  assert.ok(document.activeElement === field);
  await user.keyboard("gam{Enter}");
  assert.deepEqual(changes, [undefined, "3"]);
});

test("empty search Enter picks the first option only when unselected", async () => {
  const { user, field, changes } = mountSelect();
  await user.click(field);
  await screen.findByRole("option", { name: "alpha" });
  await user.keyboard("{Enter}");
  assert.deepEqual(changes, ["1"]);
  assert.equal(field.value, "alpha");
  cleanup();
  const selected = mountSelect("2");
  await selected.user.click(selected.field);
  await screen.findByRole("option", { name: "beta" });
  await selected.user.keyboard("{Enter}");
  assert.deepEqual(selected.changes, []);
  assert.equal(selected.field.value, "beta");
});
