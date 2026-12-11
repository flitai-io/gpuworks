import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { dom } from "./helpers/dom.ts";

// Where a sign-in returns to: ?next= is followed only for a path of this
// origin; an app's page below /app/ is loaded in full, outside the router.

const { cleanup, render, screen } = await import("@testing-library/react");
const { MemoryRouter, Route, Routes, useLocation } = await import("react-router-dom");
const { default: LoginReturn, safeNextPath, servedOutsideConsole } = await import("../src/components/LoginReturn.tsx");

afterEach(() => cleanup());
void dom;

test("a path of this origin is returned to as written", () => {
  assert.equal(safeNextPath("/deployments"), "/deployments");
  assert.equal(safeNextPath("/app/notes/studio/?lang=zh#top"), "/app/notes/studio/?lang=zh#top");
  assert.equal(safeNextPath("/apps?tab=instances&instance=app-1"), "/apps?tab=instances&instance=app-1");
});

test("anything that could leave the origin, or loop, is refused", () => {
  for (const raw of [
    null, undefined, "",
    "https://evil.example/", "http:/evil.example", "javascript:alert(1)", "evil.example/path",
    "//evil.example/", "///evil.example/", "/\\evil.example/", "\\\\evil.example", "/\\/evil.example",
    "/ /evil", "/\t/evil.example", "/\n/evil.example", " /deployments",
    "/login", "/login?next=/login",
  ]) {
    assert.equal(safeNextPath(raw), null, `${JSON.stringify(raw)} must be refused`);
  }
  // An encoded slash stays a path segment on this origin.
  assert.equal(safeNextPath("/%2F%2Fevil.example/"), "/%2F%2Fevil.example/");
});

test("only the app entries are served outside the console's router", () => {
  assert.equal(servedOutsideConsole("/app/notes/"), true);
  assert.equal(servedOutsideConsole("/app"), true);
  assert.equal(servedOutsideConsole("/apps"), false);
  assert.equal(servedOutsideConsole("/apps/instances/app-1"), false);
});

function Where() {
  const location = useLocation();
  return <div data-testid="where">{location.pathname}{location.search}</div>;
}

function mount(entry: string, leave: (url: string) => void = () => assert.fail("must not leave the console")) {
  render(
    <MemoryRouter initialEntries={[entry]}>
      <Routes>
        <Route path="/login" element={<LoginReturn fallback={<div data-testid="where">start page</div>} leave={leave} />} />
        <Route path="*" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  );
}

test("a console page in ?next= is opened in the router", async () => {
  mount("/login?next=%2Fapps%3Ftab%3Dinstances");
  assert.equal((await screen.findByTestId("where")).textContent, "/apps?tab=instances");
});

test("no ?next=, or one that leaves the origin, shows the start page", async () => {
  for (const entry of ["/login", "/login?next=https%3A%2F%2Fevil.example%2F", "/login?next=%2F%2Fevil.example", "/login?next=%2F%5Cevil.example"]) {
    mount(entry);
    assert.equal((await screen.findByTestId("where")).textContent, "start page", entry);
    cleanup();
  }
});

test("an app's page in ?next= is loaded in full, outside the router", async () => {
  const left: string[] = [];
  mount("/login?next=%2Fapp%2Fnotes%2Fstudio%2F%3Flang%3Den", (url) => left.push(url));
  await new Promise((resolve) => setTimeout(resolve, 0));
  assert.deepEqual(left, ["/app/notes/studio/?lang=en"]);
  assert.equal(screen.queryByTestId("where"), null, "the router does not move on meanwhile");
});
