// The console's own controls (ui/src/ui-kit), which are made of Zeron's, and
// the resource list every page is built on.
import { useState, type ReactNode } from "react";
import { useForm } from "react-hook-form";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import ResourceTable, { type ResourceColumn } from "@/components/resourceTable/ResourceTable";
import ClippedText from "@/ui-kit/ClippedText";
import { ConfirmPopover } from "@/ui-kit/ConfirmPopover";
import { confirm } from "@/ui-kit/feedback";
import { DateTimeRange } from "@/ui-kit/DateTimeRange";
import { FileUpload } from "@/ui-kit/FileUpload";
import { FilterChips } from "@/ui-kit/FilterChips";
import { DeployField, DeployForm, DeployList, useDeployForm } from "@/ui-kit/form/DeployForm";
import { FormField } from "@/ui-kit/form/FormField";
import { HelpTip } from "@/ui-kit/HelpTip";
import { SuggestInput } from "@/ui-kit/SuggestInput";
import { FileDrop } from "@/ui-kit/FileDrop";
import { DisabledReason } from "@/ui-kit/DisabledReason";
import { AutoTextarea } from "@/ui-kit/AutoTextarea";
import { Facts } from "@/ui-kit/Facts";
import { NumberInput } from "@/ui-kit/NumberInput";
import { DisabledScope } from "@/ui-kit/DisabledScope";
import { MultiSelect } from "@/ui-kit/MultiSelect";
import { OptionSelect } from "@/ui-kit/OptionSelect";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/ui-kit/Select";
import { Switch } from "@/ui-kit/Switch";
import SearchSelect from "@/ui-kit/SearchSelect";
import { Pager } from "@/ui-kit/Pager";
import { PasswordInput } from "@/ui-kit/PasswordInput";
import { Progress } from "@/ui-kit/Progress";
import { FramedTable } from "@/ui-kit/FramedTable";
import { Result } from "@/ui-kit/Result";
import { Segmented } from "@/ui-kit/Segmented";
import { SideDrawer } from "@/ui-kit/SideDrawer";
import { Spinner } from "@/ui-kit/Spinner";
import { Timeline } from "@/ui-kit/Timeline";
import { full, row, Sample, words } from "./sample";

const none = () => {};
const range = { from: new Date(2026, 9, 6, 8, 45, 16).getTime(), to: new Date(2026, 9, 9, 18, 30).getTime() };
type Row = { id: string; name: string; state: string };
const list: Row[] = [{ id: "a", name: "node-1", state: "running" }, { id: "b", name: words.long, state: "stopped" }];
const columns: ResourceColumn<Row>[] = [
  { key: "name", title: words.name, dataIndex: "name", width: 260, role: "name", sortValue: (one) => one.name },
  { key: "state", title: words.running, dataIndex: "state", width: 160, defaultFilteredValue: ["running", "stopped"], filters: [{ text: words.running, value: "running" }, { text: words.stopped, value: "stopped" }], onFilter: (value, one) => one.state === value },
  { key: "actions", title: words.more, width: 120, role: "actions", render: () => <Button size="sm" variant="ghost">{words.edit}</Button> },
];

function List({ data, error }: { data: Row[]; error?: Error }) {
  return <div style={full}><ResourceTable tableId="gallery" columns={columns} data={data} rowKey="id" error={error} onRefresh={none} rowSelection={{ selectedRowKeys: ["a"] }} search={{ label: words.name, text: (one) => [one.name], emptyDescription: words.empty }} emptyDescription={words.empty} /></div>;
}

function Fields() {
  const { control } = useForm({ defaultValues: { name: "", note: "" }, errors: { name: { type: "required", message: words.error } } });
  return (
    <form style={{ ...full, display: "grid", gap: 12 }}>
      <FormField control={control} name="name" label={words.name} required>{(binding) => <Input {...binding} />}</FormField>
      <FormField control={control} name="note" label={words.more} description={words.hint}>{(binding) => <Input {...binding} />}</FormField>
    </form>
  );
}

function DeployFields() {
  const form = useDeployForm({ names: [""] });
  const [saved, setSaved] = useState("");
  const rules = [{ required: true, whitespace: true, message: words.error }];
  return (
    <DeployForm form={form} onValuesChange={() => setSaved("")}>
      <form style={{ ...full, display: "grid", gap: 12 }} onSubmit={(event) => {
        event.preventDefault();
        void form.validateFields().then(
          ({ name, names }) => setSaved([name, names].flat().join(", ")),
          (error) => { if (!error?.errorFields) throw error; },
        );
      }}>
        <DeployField name="name" label={words.name} rules={rules}><Input /></DeployField>
        <DeployList name="names">{(rows, { add, remove }) => <>
          {rows.map(({ key, name }) => (
            <div key={key} className="flex min-w-0 items-end gap-2">
              <DeployField name={["names", name]} label={`${words.name} ${name + 1}`} rules={rules} className="min-w-0 flex-1">
                <Input />
              </DeployField>
              <Button type="button" variant="secondary" onClick={() => remove(name)}>{words.remove}</Button>
            </div>
          ))}
          <div style={row}>
            <Button type="button" variant="secondary" onClick={() => add("")}>{words.add}</Button>
            <Button type="submit" variant="primary">{words.save}</Button>
          </div>
        </>}</DeployList>
        {saved && <output className="break-all">{saved}</output>}
      </form>
    </DeployForm>
  );
}

function Drawer({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return <><Button variant="secondary" onClick={() => setOpen(true)}>{words.edit}</Button><SideDrawer open={open} onClose={() => setOpen(false)} title={words.title} subtitle={words.hint} footer={<Button variant="primary">{words.save}</Button>}>{children}</SideDrawer></>;
}

export function KitSamples() {
  const [choice, setChoice] = useState<string | undefined>("a");
  return (
    <>
      <Sample id="clipped-text/long"><div style={full}><ClippedText value={words.long} /></div></Sample>
      <Sample id="framed-table/facts"><div style={full}><FramedTable aria-label={words.title}><TableHeader><TableRow><TableHead>{words.name}</TableHead><TableHead>{words.running}</TableHead></TableRow></TableHeader><TableBody>{list.map((one, index) => <TableRow key={one.id} index={index}><TableCell>{one.name}</TableCell><TableCell>{one.state}</TableCell></TableRow>)}</TableBody></FramedTable></div></Sample>
      <Sample id="confirm-popover/open" open><ConfirmPopover trigger={<Button variant="secondary">{words.remove}</Button>} title={words.title} onConfirm={none} destructive>{words.hint}</ConfirmPopover></Sample>
      <Sample id="confirm/open" open><Button variant="secondary" onClick={() => confirm({ title: words.title, content: words.hint, okButtonProps: { danger: true } })}>{words.remove}</Button></Sample>
      <Sample id="date-time-range/open" open><DateTimeRange label={words.name} value={range} startFrom={range} limits={() => ({ max: range.to + 86_400_000 })} onChange={none} onClear={none} /></Sample>
      <Sample id="facts/two-columns" width={760}><div style={full}><Facts title={words.title} columns={2} items={[{ key: "a", label: words.name, value: words.running }, { key: "b", label: words.more, value: words.stopped }, { key: "c", label: words.name, value: <code>{words.long}</code>, wide: true }]} /></div></Sample>
      <Sample id="facts/plain" width={460}><div style={full}><Facts framed={false} items={[{ key: "a", label: words.name, value: words.long }, { key: "b", label: words.more, value: words.stopped }]} /></div></Sample>
      <Sample id="auto-textarea/states"><AutoTextarea style={full} aria-label={words.name} value={`${words.long}\n${words.long}`} onChange={none} minRows={2} maxRows={6} /><AutoTextarea style={full} aria-label={words.name} value={words.name} maxLength={200} counted disabled onChange={none} /></Sample>
      <Sample id="number-input/units"><NumberInput style={full} value={8} unit="GiB" onChange={none} aria-label={words.name} /><NumberInput style={full} value={3} lead={words.more} unit="s" size="sm" disabled onChange={none} aria-label={words.name} /></Sample>
      <Sample id="suggest-input/states"><div style={full}><SuggestInput aria-label={words.name} value={words.long} onChange={none} clearable options={[{ value: "a", label: words.running }]} /></div><div style={full}><SuggestInput aria-label={words.name} placeholder={words.choose} disabled options={[]} /></div></Sample>
      <Sample id="file-drop/states"><div style={{ ...full, display: "grid", gap: 12 }}><FileDrop title={words.choose} hint={words.hint} onFile={none} /><FileDrop title={words.choose} disabled onFile={none} /></div></Sample>
      <Sample id="disabled-reason/focus" focus><DisabledReason reason={words.hint}><Button variant="secondary">{words.remove}</Button></DisabledReason></Sample>
      <Sample id="file-upload/states"><FileUpload value={null} onChange={none} aria-label={words.name} /><FileUpload value={new File(["x"], "model.tar")} onChange={none} meta="1 KB" aria-label={words.name} /></Sample>
      <Sample id="filter-chips/chosen"><FilterChips label={words.name} value="a" onChange={none} items={[{ value: "a", label: words.running, count: 12 }, { value: "b", label: words.stopped, count: 0 }]} /></Sample>
      <Sample id="deploy-form/edit"><DeployFields /></Sample>
      <Sample id="form-field/states"><Fields /></Sample>
      <Sample id="help-tip/open" focus><HelpTip content={words.hint} /></Sample>
      <Sample id="multi-select/states"><div style={full}><MultiSelect aria-label={words.name} value={["a", "b"]} onChange={none} options={[{ value: "a", label: words.long }, { value: "b", label: words.running }]} /></div><div style={full}><MultiSelect aria-label={words.name} placeholder={words.choose} onChange={none} /></div></Sample>
      <Sample id="disabled-scope/locked"><DisabledScope disabled><div style={full}><MultiSelect aria-label={words.name} value={["b"]} onChange={none} options={[{ value: "b", label: words.running }]} /></div><div style={full}><OptionSelect aria-label={words.name} value="b" onChange={none} options={[{ value: "b", label: words.running }]} /></div></DisabledScope></Sample>
      <Sample id="number-input/states"><NumberInput style={full} value={8} onChange={none} aria-label={words.name} /><NumberInput style={full} value={null} disabled onChange={none} aria-label={words.name} /></Sample>
      <Sample id="search-select/choice">
        <SearchSelect aria-label={words.name} className="w-full" placeholder={words.choose} clearable value={choice} onChange={setChoice}
          options={[{ value: "a", label: words.running }, { value: "b", label: words.long }]} />
      </Sample>
      <Sample id="kit-select/keyboard">
        <Select defaultValue="a"><SelectTrigger aria-label={words.name} /><SelectContent>
          <SelectItem value="a">{words.running}</SelectItem><SelectItem value="b">{words.long}</SelectItem>
        </SelectContent></Select>
      </Sample>
      <Sample id="kit-switch/targets"><Switch label={words.on} /><Switch label={words.long} defaultChecked /></Sample>
      <Sample id="option-select/states"><div style={full}><OptionSelect aria-label={words.name} value="a" onChange={none} clearable options={[{ value: "a", label: words.long }]} /></div><div style={full}><OptionSelect aria-label={words.name} placeholder={words.choose} onChange={none} options={[]} /></div></Sample>
      <Sample id="pager/middle" width={460}><Pager page={2} pageSize={20} total={95} onChange={none} /></Sample>
      <Sample id="password-input/states"><PasswordInput defaultValue="not-a-secret" aria-label={words.name} /><PasswordInput disabled aria-label={words.name} /></Sample>
      <Sample id="progress/tones"><div style={{ ...full, display: "grid", gap: 12 }}>{(["brand", "warning", "danger"] as const).map((tone, i) => <Progress key={tone} tone={tone} value={30 * (i + 1)} label={words.running} />)}</div></Sample>
      <Sample id="result/text" width={460}><Result title={words.title} description={words.hint} actions={<Button variant="primary">{words.save}</Button>} /></Sample>
      <Sample id="segmented/items"><Segmented label={words.name} value="a" onChange={none} options={[{ value: "a", label: words.running }, { value: "b", label: words.stopped }, { value: "c", label: words.failed, disabled: true }]} /></Sample>
      <Sample id="side-drawer/open" open><Drawer>{words.long}</Drawer></Sample>
      <Sample id="spinner/label"><div style={row}><Spinner label={words.running} /></div></Sample>
      <Sample id="timeline/items"><Timeline label={words.name} items={[{ key: "a", title: words.running, time: "10:00" }, { key: "b", title: words.failed, description: words.long }]} /></Sample>
      <Sample id="resource-table/rows" width={900}><List data={list} /></Sample>
      <Sample id="resource-table/empty" width={900}><List data={[]} /></Sample>
      <Sample id="resource-table/error" width={900}><List data={[]} error={new Error(words.failed)} /></Sample>
    </>
  );
}
