// The Zeron components a page seldom puts on its own: navigation, layout,
// lists and the pieces other components are made of.
import { useState } from "react";
import { Alert, AlertAction, AlertDescription, AlertIcon, AlertTitle } from "@/components/ui/alert";
import { Breadcrumb, BreadcrumbItem, BreadcrumbLink, BreadcrumbList, BreadcrumbPage, BreadcrumbSeparator } from "@/components/ui/breadcrumb";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Checkbox } from "@/components/ui/checkbox";
import { CheckboxGroup, CheckboxItem } from "@/components/ui/checkbox-group";
import { Combobox, ComboboxContent, ComboboxEmpty, ComboboxInput, ComboboxItem, ComboboxList } from "@/components/ui/combobox";
import { DataTable, DataTableColumnHeader, useDataTable } from "@/components/ui/data-table";
import { InfoItem, InfoItemTitle, InfoItemValue } from "@/components/ui/info-item";
import { MobileDrawer } from "@/components/ui/mobile-drawer";
import { NavItem, NavItemContent, NavItemLabel, NavItemLeading, NavItemTrigger } from "@/components/ui/nav-item";
import { NavMenu } from "@/components/ui/nav-menu";
import { PageActions, PageDescription, PageHeader, PageHeaderContent, PageLayout, PageTitle } from "@/components/ui/page-layout";
import { ScrollArea } from "@/components/ui/scroll-area";
import { Sidebar, SidebarContent, SidebarGroup, SidebarGroupContent, SidebarGroupLabel, SidebarProvider } from "@/components/ui/sidebar";
import { SortableCollection, type SortableCollectionItem } from "@/components/ui/sortable-collection";
import { ConsoleIcon } from "@/ui-kit/consoleIcons";
import { Counter, full, row, Sample, words } from "./sample";

const Refresh = ConsoleIcon.refresh, Settings = ConsoleIcon.settings;
type Row = { id: string; name: string; state: string };
const rows: Row[] = [{ id: "a", name: "node-1", state: words.running }, { id: "b", name: words.long, state: words.stopped }, { id: "c", name: "node-3", state: words.failed }];

function TableSample({ empty = false }: { empty?: boolean }) {
  const { table } = useDataTable<Row>({
    data: empty ? [] : rows, getRowId: (one) => one.id, initialState: { rowSelection: { a: true }, columnPinning: { left: ["name"] } },
    columns: [
      { id: "select", size: 40, header: () => null, cell: ({ row: one }) => <Checkbox aria-label={one.original.name} checked={one.getIsSelected()} /> },
      { accessorKey: "name", header: ({ column }) => <DataTableColumnHeader column={column} label={words.name} /> },
      { accessorKey: "state", header: words.running },
    ],
  });
  return <DataTable table={table} aria-label={words.name} emptyMessage={words.empty} style={full} />;
}

function Reorder() {
  const [items, setItems] = useState<SortableCollectionItem[]>(rows.map((one) => ({ id: one.id, title: one.name, removable: one.id !== "a" })));
  return <SortableCollection style={full} items={items} onItemsChange={setItems} reorderLabel={(name) => `${words.sort} ${name}`} />;
}

function Nav() {
  return (
    <NavMenu activeValue="a" aria-label={words.name} style={full}>
      <NavItem value="a"><NavItemTrigger href="#a"><NavItemLeading><Refresh size={16} /></NavItemLeading><NavItemContent><NavItemLabel>{words.running}</NavItemLabel></NavItemContent></NavItemTrigger></NavItem>
      <NavItem value="b"><NavItemTrigger href="#b"><NavItemLeading><Settings size={16} /></NavItemLeading><NavItemContent><NavItemLabel>{words.long}</NavItemLabel></NavItemContent></NavItemTrigger></NavItem>
    </NavMenu>
  );
}

function PhoneDrawer() {
  const [open, setOpen] = useState(false);
  return <><Button variant="secondary" onClick={() => setOpen(true)}>{words.more}</Button><MobileDrawer open={open} onClose={() => setOpen(false)} ariaLabel={words.more}><Nav /></MobileDrawer></>;
}

function Checks() {
  const [checked, setChecked] = useState(new Set([0]));
  const flip = (index: number) => setChecked((now) => { const next = new Set(now); if (!next.delete(index)) next.add(index); return next; });
  return <CheckboxGroup checkedIndices={checked} aria-label={words.name}>{[words.running, words.stopped].map((label, index) => <CheckboxItem key={label} index={index} label={label} checked={checked.has(index)} onToggle={() => flip(index)} />)}</CheckboxGroup>;
}

function Pick() {
  return (
    <Combobox items={[words.running, words.stopped, words.long]} defaultValue={words.running}>
      <ComboboxInput placeholder={words.choose} aria-label={words.name} triggerAriaLabel={words.more} />
      <ComboboxContent><ComboboxEmpty>{words.empty}</ComboboxEmpty><ComboboxList>{(item: string) => <ComboboxItem key={item} value={item}>{item}</ComboboxItem>}</ComboboxList></ComboboxContent>
    </Combobox>
  );
}

export function MoreSamples() {
  return (
    <>
      <Sample id="alert/tones" width={460}>{(["neutral", "info", "success", "warning", "danger"] as const).map((status) => <Alert key={status} status={status} style={full}><AlertIcon><Settings size={16} /></AlertIcon><AlertTitle>{words.failed}</AlertTitle><AlertDescription>{words.long}</AlertDescription>{status === "danger" && <AlertAction><Button size="sm" variant="secondary">{words.edit}</Button></AlertAction>}</Alert>)}</Sample>
      <Sample id="breadcrumb/trail"><Breadcrumb><BreadcrumbList><BreadcrumbItem><BreadcrumbLink href="#a">{words.name}</BreadcrumbLink></BreadcrumbItem><BreadcrumbSeparator /><BreadcrumbItem><BreadcrumbPage>{words.edit}</BreadcrumbPage></BreadcrumbItem></BreadcrumbList></Breadcrumb></Sample>
      <Sample id="card/states"><Card style={full}><CardHeader><CardTitle>{words.title}</CardTitle><CardDescription>{words.hint}</CardDescription></CardHeader><CardContent>{words.long}</CardContent></Card><Card style={full} selected onClick={() => {}} label={words.edit}><CardHeader><CardTitle>{words.edit}</CardTitle></CardHeader></Card></Sample>
      <Sample id="checkbox-group/items"><Checks /></Sample>
      <Sample id="combobox/closed"><Pick /></Sample>
      <Sample id="combobox/open" open><Pick /></Sample>
      {Counter && <Sample id="counter/values"><div style={row}><Counter value={3} /><Counter value={1200} /><Counter value={8} tone="brand" /></div></Sample>}
      <Sample id="data-table/rows" width={640}><TableSample /></Sample>
      <Sample id="data-table/empty" width={640}><TableSample empty /></Sample>
      <Sample id="info-item/value"><InfoItem style={full}><InfoItemTitle>{words.running}</InfoItemTitle><InfoItemValue>1,204</InfoItemValue></InfoItem></Sample>
      <Sample id="mobile-drawer/open" open><PhoneDrawer /></Sample>
      <Sample id="nav-menu/items" width={240}><Nav /></Sample>
      <Sample id="page-layout/header" width={640}><PageLayout style={full}><PageHeader><PageHeaderContent><PageTitle>{words.title}</PageTitle><PageDescription>{words.hint}</PageDescription></PageHeaderContent><PageActions><Button variant="primary">{words.add}</Button></PageActions></PageHeader></PageLayout></Sample>
      <Sample id="scroll-area/list"><ScrollArea style={{ ...full, height: 80 }}>{Array.from({ length: 8 }, (_, i) => <div key={i}>node-{i}</div>)}</ScrollArea></Sample>
      <Sample id="sidebar/open" width={260}><SidebarProvider breakpointBehavior="collapse"><div style={{ display: "flex", height: 200 }}><Sidebar collapsible="none" width="220px" ariaLabel={words.name}><SidebarContent><SidebarGroup><SidebarGroupLabel>{words.name}</SidebarGroupLabel><SidebarGroupContent><Nav /></SidebarGroupContent></SidebarGroup></SidebarContent></Sidebar></div></SidebarProvider></Sample>
      <Sample id="sortable-collection/items"><Reorder /></Sample>
    </>
  );
}
