import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import React from "react";
import { i18n, systemVersion, zhImages } from "./helpers/imagesHarness.ts";
import { I18nextProvider } from "react-i18next";
import type { ImageCatalogEntry } from "../src/api.ts";

const { cleanup, render, screen } = await import("@testing-library/react");
const { Table } = await import("antd");
const { buildVersionColumns } = await import("../src/pages/images/ImageVersionColumns.tsx");
afterEach(cleanup);

test("a workspace snapshot says it is one, under its name, and a version in use says how often", () => {
  const rows: ImageCatalogEntry[] = [
    { ...systemVersion, id: 21, image_ref: "gpuworks.local/workspace-snapshot:ws-0123456789ab-1", name: "alice-dev-base",
      source: "snapshot", reference_count: 0, deprecated: false },
    { ...systemVersion, id: 22, image_ref: "example/dev:1", name: "example/dev:1", source: "custom", reference_count: 2, deprecated: false },
  ];
  const columns = buildVersionColumns({ seriesEnabled: true, onSelect: () => {}, onToggle: () => {} }, i18n.getFixedT("zh", "images"));
  render(<I18nextProvider i18n={i18n}><Table rowKey="id" columns={columns} dataSource={rows} pagination={false} /></I18nextProvider>);
  assert.equal(screen.getAllByText(zhImages.versionTable.snapshot).length, 1);
  assert.ok(screen.getByText("alice-dev-base"));
  assert.ok(screen.getByText(zhImages.versionTable.inUse.replace("{{count}}", "2")));
  assert.equal(screen.queryByText(zhImages.versionTable.inUse.replace("{{count}}", "0")), null);
});
