import assert from "node:assert/strict";
import { after, afterEach, beforeEach, test } from "node:test";
import React from "react";
import { I18nextProvider } from "react-i18next";
import { createI18n, dom } from "./helpers/dom.ts";
import { trackMessageChannels } from "./helpers/trackedMessageChannels.ts";
import { benchmarkRunsPage } from "./helpers/listPage.ts";
import type { BenchmarkMeta, BenchmarkRun, ListQuery } from "../src/api";

// The evaluations list is one page of the runs, as GET /api/v1/benchmarks
// answers it: the page and the status filter are the server's, the total
// counts every match, and a filter that matches nothing is worded as such
// instead of as "no evaluations yet".

const closeChannels = trackMessageChannels();
Object.defineProperty(dom.window.document, "hidden", { value: false, configurable: true });
Object.defineProperty(globalThis, "localStorage", { value: dom.window.localStorage, configurable: true });
class Events { addEventListener() {} removeEventListener() {} close() {} }
Object.defineProperty(globalThis, "EventSource", { value: Events, configurable: true });
const { i18n, locale } = await createI18n(["evaluations"]);
const { cleanup, fireEvent, render, screen, waitFor, within } = await import("@testing-library/react");
const userEvent = (await import("@testing-library/user-event")).default;
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const { FeedbackHost, message } = await import("../src/ui-kit/feedback/index.tsx");
const { api } = await import("../src/api.ts");
const { default: EvaluationsPage } = await import("../src/pages/EvaluationsPage.tsx");

const e = locale.evaluations;
const c = locale.common;
const meta = {
	modes: [{ value: "grid", label: { en: "Parameter scan", zh: "参数扫描" }, description: { en: "d", zh: "d" } }],
	statuses: [
		{ value: "running", label: { en: "Running", zh: "运行中" }, color: "blue" },
		{ value: "done", label: { en: "Done", zh: "完成" }, color: "green" },
		{ value: "failed", label: { en: "Failed", zh: "失败" }, color: "red" },
	],
	conflict_kinds: [],
	queue_max_wait_s: 86400,
	mode_defaults: { grid: { concurrency: [1], isl: [128], osl: [128], requests_per_point_multiplier: 10 } },
	datasets: [{ value: "random", label: { en: "Random", zh: "随机" } }],
	sla_constraints: [],
	detail_cap_mb: { default: 20, min: 1, max: 50 },
	load_defaults: { warmup_requests: 1, max_warmup_requests: 1000, request_timeout_s: 600, min_request_timeout_s: 10, max_request_timeout_s: 7200, burstiness: 1, point_duration_s: 60, min_point_duration_s: 5, max_point_duration_s: 3600, min_open_loop_requests: 20, max_request_rate: 10000, max_request_rates: 32, max_burstiness: 100, max_in_flight: 100000, ignore_eos: true, ignore_eos_datasets: ["random", "agentic"] },
	tokenizer_schemes: { huggingface: "hf", modelscope: "ms" },
	agentic_presets: [],
	agentic_defaults: { preset: "agentic-80k-v1", turns: 13, subsequent_turn_input_tokens: 753, output_tokens: 220, seed: 42, concurrency: [1], sessions_per_point: { "1": 4 }, sessions_per_concurrency: 2, min_sessions_per_point: 4 },
	dataset_profiles: {},
	objectives: [{ value: "output_tps", label: { en: "Output", zh: "输出" } }],
} as unknown as BenchmarkMeta;

// 45 ended runs, newest first as the server lists them: ids 45..1, every
// fifth failed.
const runs = Array.from({ length: 45 }, (_, index) => {
	const id = 45 - index;
	return {
		id, name: `run-${id}`, target_kind: "external", base_url: "http://endpoint.test", model: "m", load_origin: "server", num_gpus: 0, mode: "grid",
		dataset: { kind: "random" }, search: {}, keep_detail: false, detail_cap_mb: 20, created_at: "2026-12-04T08:00:00Z", queue_wait_ms: null,
		state: id % 5 === 0 ? "failed" : "done", can_cancel: false, can_delete: true, ended: true,
	} as unknown as BenchmarkRun;
});

const originals = { ...api };
let queries: ListQuery[] = [];
function serve(all: BenchmarkRun[]) {
	api.benchmarksPage = async (query) => { queries.push({ ...query }); return benchmarkRunsPage(all, query); };
	api.benchmarkMeta = async () => meta;
}
beforeEach(() => { localStorage.clear(); queries = []; });
afterEach(() => { message.destroy(); cleanup(); Object.assign(api, originals); });
after(() => closeChannels());

function LocationProbe() {
	const location = useLocation();
	return <div data-testid="loc">{location.pathname}{location.search}</div>;
}

function mount() {
	render(
		<I18nextProvider i18n={i18n}>
			<FeedbackHost />
			<MemoryRouter initialEntries={["/evaluations"]}>
				<Routes>
					<Route path="/evaluations" element={<EvaluationsPage />} />
					<Route path="/evaluations/compare" element={<LocationProbe />} />
				</Routes>
			</MemoryRouter>
		</I18nextProvider>,
	);
	return userEvent.setup({ document: dom.window.document });
}
const shown = () => screen.getAllByRole("link", { name: /^run-\d+$/ }).map((button) => button.textContent);

test("the list reads one page, counts every run, and asks the server for the next page", async () => {
	serve(runs);
	mount();
	await screen.findByRole("link", { name: "run-45" });
	assert.deepEqual(queries[0], { q: "", state: [], page: 1, page_size: 20 });
	assert.deepEqual(shown(), runs.slice(0, 20).map((run) => run.name));
	// The total is the server's count of every run, not the rows on the page.
	assert.ok(screen.getByText("45 items"));
	fireEvent.click(screen.getByRole("button", { name: "Next page" }));
	await screen.findByRole("link", { name: "run-25" });
	assert.deepEqual(queries.at(-1), { q: "", state: [], page: 2, page_size: 20 });
	assert.deepEqual(shown(), runs.slice(20, 40).map((run) => run.name));
});

test("the status filter is the server's: it finds runs on other pages and starts again at page one", async () => {
	serve(runs);
	const user = mount();
	await screen.findByRole("link", { name: "run-45" });
	fireEvent.click(screen.getByRole("button", { name: "Next page" }));
	await screen.findByRole("link", { name: "run-25" });
	await user.click(screen.getByRole("button", { name: `Filter by ${e.list.column.status}` }));
	await user.click(await screen.findByRole("checkbox", { name: "Failed" }));
	await waitFor(() => assert.deepEqual(queries.at(-1), { q: "", state: ["failed"], page: 1, page_size: 20 }));
	// Failed runs from every page of the unfiltered list, and their count.
	await waitFor(() => assert.deepEqual(shown(), ["run-45", "run-40", "run-35", "run-30", "run-25", "run-20", "run-15", "run-10", "run-5"]));
	assert.ok(screen.getByText("9 items"));
});

test("a filter nothing matches says so and can be cleared; it is not the first-run empty state", async () => {
	serve(runs);
	const user = mount();
	await screen.findByRole("link", { name: "run-45" });
	await user.click(screen.getByRole("button", { name: `Filter by ${e.list.column.status}` }));
	await user.click(await screen.findByRole("checkbox", { name: "Running" }));
	assert.ok(await screen.findByText(e.list.emptyFiltered));
	assert.equal(screen.queryByText(e.list.empty), null);
	await user.keyboard("{Escape}");
	await user.click(screen.getByRole("button", { name: "Clear filters" }));
	await screen.findByRole("link", { name: "run-45" });
	assert.deepEqual(queries.at(-1), { q: "", state: [], page: 1, page_size: 20 });
});

test("the search is the server's: it starts at page one, says when nothing matches, and never falls back to the first-run state", async () => {
	serve(runs);
	const user = mount();
	await screen.findByRole("link", { name: "run-45" });
	fireEvent.click(screen.getByRole("button", { name: "Next page" }));
	await screen.findByRole("link", { name: "run-25" });
	const box = screen.getByRole("searchbox", { name: e.list.search });
	await user.type(box, "run-1");
	await waitFor(() => assert.deepEqual(shown(), ["run-19", "run-18", "run-17", "run-16", "run-15", "run-14", "run-13", "run-12", "run-11", "run-10", "run-1"]));
	assert.deepEqual(queries.at(-1), { q: "run-1", state: [], page: 1, page_size: 20 });
	await user.type(box, "-none");
	await screen.findByText(e.list.noMatch);
	// While the cleared list is being read, the last (empty) answer is still held: it is not "no evaluations yet".
	let answer = () => {};
	const gate = new Promise<void>((resolve) => { answer = resolve; });
	api.benchmarksPage = async (query) => { await gate; return benchmarkRunsPage(runs, query); };
	await user.click(within(screen.getByRole("table")).getByRole("button", { name: "Clear" }));
	assert.equal(screen.queryByText(e.list.empty) === null, true);
	assert.ok(box.isConnected, "the search box stays");
	answer();
	await screen.findByRole("link", { name: "run-45" });
});

test("with no run at all the page offers the questions to start from", async () => {
	serve([]);
	mount();
	assert.ok(await screen.findByText(e.list.empty));
	assert.ok(screen.getByText("Parameter scan"));
	assert.equal(screen.queryByRole("button", { name: "Next page" }), null);
});

test("a failed read shows the error with a retry that reads the page again", async () => {
	let fail = true;
	api.benchmarkMeta = async () => meta;
	api.benchmarksPage = async (query) => {
		queries.push({ ...query });
		if (fail) throw new Error("boom");
		return benchmarkRunsPage(runs, query);
	};
	const user = mount();
	assert.ok(await screen.findByText(e.list.loadFailed));
	assert.ok(screen.getByText("boom"));
	fail = false;
	await user.click(screen.getByRole("button", { name: /Retry/ }));
	await screen.findByRole("link", { name: "run-45" });
});

test("a spinner shows until the first page answers, and neither the empty state nor a table before it", async () => {
	let release!: () => void;
	const gate = new Promise<void>((resolve) => { release = resolve; });
	api.benchmarkMeta = async () => meta;
	api.benchmarksPage = async (query) => { await gate; return benchmarkRunsPage(runs, query); };
	mount();
	const spinner = await screen.findByRole("status");
	assert.equal(spinner.textContent, c.picker.loading);
	assert.equal(Boolean(spinner.closest('[aria-busy="true"]')), true);
	// Not knowing yet is neither "no evaluations" nor an empty table.
	assert.equal(screen.queryByText(e.list.empty), null);
	assert.equal(screen.queryByRole("table"), null);
	assert.equal(screen.queryByRole("button", { name: "Next page" }), null);
	release();
	await screen.findByRole("link", { name: "run-45" });
	assert.equal(screen.queryByRole("status"), null);
	assert.equal(Boolean(document.querySelector('[aria-busy="true"]')), false);
});

test("paging and the status filter work from the keyboard", async () => {
	serve(runs);
	const user = mount();
	await screen.findByRole("link", { name: "run-45" });
	// The pager: focus Next page and press Enter, then Previous page with Space.
	screen.getByRole("button", { name: "Next page" }).focus();
	await user.keyboard("{Enter}");
	await screen.findByRole("link", { name: "run-25" });
	assert.deepEqual(queries.at(-1), { q: "", state: [], page: 2, page_size: 20 });
	screen.getByRole("button", { name: "Previous page" }).focus();
	await user.keyboard(" ");
	await screen.findByRole("link", { name: "run-45" });
	assert.deepEqual(queries.at(-1), { q: "", state: [], page: 1, page_size: 20 });
	// The filter: open it with Enter, tick Failed with Space, close with Escape.
	screen.getByRole("button", { name: `Filter by ${e.list.column.status}` }).focus();
	await user.keyboard("{Enter}");
	(await screen.findByRole("checkbox", { name: "Failed" })).focus();
	await user.keyboard(" ");
	await waitFor(() => assert.deepEqual(queries.at(-1), { q: "", state: ["failed"], page: 1, page_size: 20 }));
	await user.keyboard("{Escape}");
	await waitFor(() => assert.equal(screen.queryByRole("checkbox", { name: "Failed" }), null));
	assert.deepEqual(shown().slice(0, 2), ["run-45", "run-40"]);
	// A run's name is a link: Enter opens it (the route changes away from the list).
	screen.getByRole("link", { name: "run-45" }).focus();
	await user.keyboard("{Enter}");
	await waitFor(() => assert.equal(screen.queryByRole("link", { name: "run-45" }), null));
});

test("cancelling delete confirmation sends no request; confirming deletes, refetches, and shows a toast", async () => {
	let list = runs.slice(0, 3);
	const deleted: number[] = [];
	api.benchmarkMeta = async () => meta;
	api.benchmarksPage = async (query) => { queries.push({ ...query }); return benchmarkRunsPage(list, query); };
	api.deleteBenchmark = (async (id: number) => {
		deleted.push(id);
		list = list.filter((item) => item.id !== id);
		return {};
	}) as never;
	const user = mount();
	const row45 = (await screen.findByRole("link", { name: "run-45" })).closest("tr") as HTMLElement;
	await user.click(within(row45).getByRole("button", { name: e.list.delete }));
	assert.ok(await screen.findByText(e.list.deleteTitle));
	assert.ok(screen.getByText(e.list.deleteDescription));
	await user.click(screen.getByRole("button", { name: c.actions.cancel }));
	await waitFor(() => assert.equal(screen.queryByText(e.list.deleteTitle), null));
	assert.deepEqual(deleted, []);

	await user.click(within(row45).getByRole("button", { name: e.list.delete }));
	await screen.findByText(e.list.deleteTitle);
	await user.click(screen.getByRole("button", { name: c.actions.confirm }));
	await waitFor(() => assert.deepEqual(deleted, [45]));
	assert.ok(await screen.findByText(e.list.deleted));
	await waitFor(() => assert.equal(screen.queryByRole("link", { name: "run-45" }), null));
	assert.ok(screen.getByRole("link", { name: "run-44" }));
});

test("a failed delete shows the server error message and keeps the run in the list", async () => {
	serve(runs.slice(0, 2));
	api.deleteBenchmark = (async () => { throw new Error("delete refused"); }) as never;
	const user = mount();
	const row45 = (await screen.findByRole("link", { name: "run-45" })).closest("tr") as HTMLElement;
	await user.click(within(row45).getByRole("button", { name: e.list.delete }));
	await screen.findByText(e.list.deleteTitle);
	await user.click(screen.getByRole("button", { name: c.actions.confirm }));
	assert.ok(await screen.findByText("delete refused"));
	assert.ok(screen.getByRole("link", { name: "run-45" }));
});

test("selecting 2 to 5 runs enables Compare, caps at 5, and navigates with selected IDs", async () => {
	serve(runs.slice(0, 6));
	const user = mount();
	await screen.findByRole("link", { name: "run-45" });
	const compareButton = () => screen.getByRole("button", { name: /Compare \(/ }) as HTMLButtonElement;
	assert.equal(compareButton().disabled, true);
	const checkboxFor = (id: number) => within((screen.getByRole("link", { name: `run-${id}` }).closest("tr") as HTMLElement)).getByRole("checkbox");
	await user.click(checkboxFor(45));
	assert.equal(compareButton().disabled, true);
	await user.click(checkboxFor(44));
	assert.equal(compareButton().disabled, false);
	await user.click(checkboxFor(43));
	await user.click(checkboxFor(42));
	await user.click(checkboxFor(41));
	// A 6th row cannot be selected once 5 runs are picked.
	assert.equal(checkboxFor(40).getAttribute("aria-disabled"), "true");
	await user.click(compareButton());
	assert.equal((await screen.findByTestId("loc")).textContent, "/evaluations/compare?ids=41%2C42%2C43%2C44%2C45");
});

test("a run that cannot be deleted disables its delete button and does not open confirmation", async () => {
	serve([{ ...runs[0], can_delete: false }]);
	const user = mount();
	const row = (await screen.findByRole("link", { name: "run-45" })).closest("tr") as HTMLElement;
	const button = within(row).getByRole("button", { name: e.list.delete }) as HTMLButtonElement;
	assert.equal(button.disabled, true);
	await user.click(button);
	assert.equal(screen.queryByText(e.list.deleteTitle), null);
});

test("run names link to details and comparison keeps the table's numeric key order", async () => {
	serve(runs.slice(0, 2));
	const user = mount();
	for (const id of [45, 44]) {
		const link = await screen.findByRole("link", { name: `run-${id}` });
		assert.equal(link.getAttribute("href"), `/evaluations/${id}`);
		await user.click(within(link.closest("tr")!).getByRole("checkbox"));
	}
	await user.click(screen.getByRole("button", { name: /Compare \(/ }));
	assert.equal((await screen.findByTestId("loc")).textContent, "/evaluations/compare?ids=44%2C45");
});
