// The studio below a path (/app/<name>/ on the platform): the base comes from the
// meta tag the service writes into index.html and prefixes every app-absolute URL.
import { readBasePath, routerBasename, withBase } from "../src/basePath";

function docWith(content: string | null): Document {
  const doc = document.implementation.createHTMLDocument("t");
  if (content !== null) {
    const meta = doc.createElement("meta");
    meta.setAttribute("name", "evalscope-base-path");
    meta.setAttribute("content", content);
    doc.head.appendChild(meta);
  }
  return doc;
}

describe("base path", () => {
  it("reads the service's meta tag", () => {
    expect(readBasePath(docWith("/app/evalscope"))).toBe("/app/evalscope");
    expect(readBasePath(docWith("/app/evalscope/"))).toBe("/app/evalscope");
    expect(readBasePath(docWith(""))).toBe("");
    expect(readBasePath(docWith(null))).toBe("");
  });

  it("ignores a malformed base instead of building URLs from it", () => {
    for (const bad of ["app", "/a/../b", "//evil.example", "/a b", "javascript:alert(1)", '/a"b']) {
      expect(readBasePath(docWith(bad))).toBe("");
    }
  });

  it("prefixes app-absolute paths once and leaves everything else", () => {
    expect(withBase("/api/v1/studio/info", "/app/x")).toBe("/app/x/api/v1/studio/info");
    expect(withBase("/app/x/api/v1/studio/info", "/app/x")).toBe("/app/x/api/v1/studio/info");
    expect(withBase("/dashboard", "/app/x")).toBe("/app/x/dashboard");
    expect(withBase("/dashboard", "")).toBe("/dashboard");
    expect(withBase("https://example.com/a", "/app/x")).toBe("https://example.com/a");
    expect(withBase("//example.com/a", "/app/x")).toBe("//example.com/a");
    expect(withBase("data:text/plain,x", "/app/x")).toBe("data:text/plain,x");
  });

  it("puts the router below <base>/studio", () => {
    expect(routerBasename("")).toBe("/studio");
    expect(routerBasename("/app/x")).toBe("/app/x/studio");
  });
});
