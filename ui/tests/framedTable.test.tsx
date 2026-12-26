import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { FramedTable, RowExpandButton } from "../src/ui-kit/FramedTable";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../src/components/ui/table";

test("FramedTable frames Zeron's plain table: header on its own surface, medium weight, readable cells", () => {
  const html = renderToStaticMarkup(<FramedTable aria-label="Facts" size="sm" className="table-fixed" containerClassName="mt-2">
    <TableHeader><TableRow><TableHead>Name</TableHead></TableRow></TableHeader>
    <TableBody><TableRow><TableCell>a</TableCell></TableRow></TableBody>
  </FramedTable>);
  assert.match(html, /data-slot="table-container" class="[^"]*border-border[^"]*bg-surface-floating[^"]*mt-2/);
  assert.match(html, /<table[^>]*class="[^"]*text-label[^"]*text-fg-default[^"]*table-fixed[^>]*aria-label="Facts"/);
  assert.match(html, /<th [^>]*font-medium/);
  assert.equal(/surface-raised|font-semibold/.test(html), false);
});

test("the row toggle keeps a ghost button and changes direction with its state", () => {
  const icons = [false, true].map(expanded => {
    const label = expanded ? "Collapse group" : "Expand group";
    const html = renderToStaticMarkup(<RowExpandButton expanded={expanded} label={label} onToggle={() => {}} />);
    assert.ok(html.includes(`aria-expanded="${expanded}"`));
    assert.ok(html.includes(`aria-label="${label}"`));
    assert.ok(html.includes('bg-transparent group-hover/button:bg-hover'));
    return html.match(/<svg.*?<\/svg>/)?.[0];
  });
  assert.notEqual(icons[0], icons[1]);
});
