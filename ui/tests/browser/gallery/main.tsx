// The component gallery: every shared component in the states a page can put it
// in, on one page. component-gallery.mjs photographs it on two builds, so a
// component upgrade is reviewed here once instead of on every page.
//
// A sample is <Sample id="component/state">. Add one when a component gains a
// state the pages use; tests/componentGallery.test.ts fails for a component
// without any. Popups carry `open`: the default trigger is the first button.
import { useState } from "react";
import { createRoot } from "react-dom/client";
import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/components/ui/accordion";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Container, ContainerBody, ContainerHeader } from "@/components/ui/container";
import { DetailList, DetailListItem, DetailListLabel, DetailListValue } from "@/components/ui/detail-list";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { DropdownContent, DropdownMenu, DropdownSeparator, DropdownTrigger } from "@/components/ui/dropdown";
import { Empty, EmptyDescription, EmptyHeader, EmptyTitle } from "@/components/ui/empty";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { InputGroup, InputGroupAddon, InputGroupInput } from "@/components/ui/input-group";
import { MenuItem } from "@/components/ui/menu-item";
import { MetricCard } from "@/components/ui/metric-card";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";
import { RadioGroup, RadioItem } from "@/components/ui/radio-group";
import { Select, SelectContent, SelectItem, SelectTrigger } from "@/components/ui/select";
import { Slider, type SliderValue } from "@/components/ui/slider";
import { WizardSteps } from "@/ui-kit/WizardSteps";
import { Stepper, StepperIndicator, StepperItem, StepperList, StepperTitle, StepperTrigger } from "@/components/ui/stepper";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { toast } from "@/components/ui/toast";
import { Tooltip } from "@/components/ui/tooltip";
import i18n, { loadConsoleLanguage } from "@/i18n";
import { FeedbackHost } from "@/ui-kit/feedback";
import { Notice } from "@/ui-kit/Notice";
import { KitSamples } from "./kit";
import { MoreSamples } from "./more";
import { language, selectedSample, Sample, TabItem, Tabs, TabsList, full, row, words } from "./sample";
import "@/app.css";
import "@/theme/layers.css";

const variants = ["primary", "secondary", "tertiary", "ghost"] as const;
const sizes = ["xs", "sm", "md", "lg"] as const;
const colors = ["gray", "blue", "green", "amber", "red", "purple"] as const;

function TabsSample({ variant }: { variant: "pill" | "underline" }) {
  const [value, setValue] = useState("a");
  return (
    <Tabs value={value} onValueChange={setValue} variant={variant}>
      <TabsList><TabItem value="a" label={words.name} /><TabItem value="b" label={words.running} badge={12} /><TabItem value="c" label={words.more} disabled /></TabsList>
    </Tabs>
  );
}

function Gallery() {
  const [level, setLevel] = useState<SliderValue>(40);
  return (
    <main data-sample={selectedSample()} className="app-shell bg-surface-base text-fg-default" style={{ display: "flex", flexWrap: "wrap", alignItems: "flex-start", padding: 16, height: "auto", overflow: "visible" }}>
      <Sample id="button/variants">{variants.map((v) => <div key={v} style={row}><Button variant={v}>{words.save}</Button><Button variant={v} disabled>{words.save}</Button><Button variant={v} loading>{words.save}</Button></div>)}</Sample>
      <Sample id="button/sizes"><div style={row}>{sizes.map((s) => <Button key={s} size={s} variant="secondary">{words.save}</Button>)}</div><Button variant="secondary">{words.long}</Button></Sample>
      <Sample id="button/focus" focus><Button variant="secondary">{words.save}</Button></Sample>
      <Sample id="badge/colors"><div style={row}>{colors.map((c) => <Badge key={c} color={c}>{words.running}</Badge>)}</div><div style={row}>{colors.map((c) => <Badge key={c} color={c} variant="dot" size="sm">{words.running}</Badge>)}</div></Sample>
      <Sample id="badge/status"><div style={row}><Badge status="success">{words.running}</Badge><Badge status="warning">{words.stopped}</Badge><Badge status="danger">{words.failed}</Badge><Badge status="info">{words.edit}</Badge></div><Badge size="lg">{words.long.slice(0, 24)}</Badge></Sample>
      <Sample id="input/states"><Input style={full} placeholder={words.name} /><Input style={full} defaultValue={words.long} /><Input style={full} disabled defaultValue={words.name} /><Input style={full} aria-invalid defaultValue="?" /></Sample>
      <Sample id="input/focus" focus><Input style={full} defaultValue={words.name} /></Sample>
      <Sample id="input-group/affix"><InputGroup><InputGroupInput defaultValue="80" /><InputGroupAddon align="inline-end">GB</InputGroupAddon></InputGroup></Sample>
      <Sample id="input-group/focus" focus><InputGroup><InputGroupInput defaultValue="80" /><InputGroupAddon align="inline-end">GB</InputGroupAddon></InputGroup></Sample>
      <Sample id="textarea/states"><Textarea style={full} defaultValue={words.long} /><Textarea style={full} aria-invalid defaultValue="?" /></Sample>
      <Sample id="field/form">
        <Field style={full}><FieldLabel>{words.name}</FieldLabel><Input /><FieldDescription>{words.hint}</FieldDescription></Field>
        <Field style={full} invalid><FieldLabel>{words.name}</FieldLabel><Input /><FieldError match>{words.error}</FieldError></Field>
      </Sample>
      <Sample id="checkbox/states"><div style={row}><Checkbox aria-label="off" /><Checkbox aria-label="on" checked /><Checkbox aria-label="some" indeterminate /><Checkbox aria-label="off disabled" disabled /><Checkbox aria-label="on disabled" checked disabled /></div></Sample>
      <Sample id="checkbox/focus" focus><Checkbox aria-label="focused" /></Sample>
      <Sample id="radio/states"><RadioGroup value="a" onValueChange={() => {}} aria-label={words.name}><RadioItem index={0} value="a" label={words.running} /><RadioItem index={1} value="b" label={words.stopped} /></RadioGroup></Sample>
      <Sample id="switch/states"><Switch label={words.on} /><Switch label={words.on} checked onCheckedChange={() => {}} /><Switch label={words.on} checked disabled onCheckedChange={() => {}} /></Sample>
      <Sample id="slider/levels">
        <Slider value={level} onChange={setLevel} />
        <Slider value={[20, 80]} onChange={() => {}} disabled />
      </Sample>
      <Sample id="stepper/wizard"><WizardSteps current={1} titles={["Basic", "Scope", "Cache", "Confirm"]} /></Sample>
      <Sample id="stepper/progress">
        <Stepper defaultValue="edit" className="w-full">
          <StepperList>
            {(["choose", "edit", "save"] as const).map(key => (
              <StepperItem key={key} value={key} completed={key === "choose"}>
                <StepperTrigger><StepperIndicator /><StepperTitle>{words[key]}</StepperTitle></StepperTrigger>
              </StepperItem>
            ))}
          </StepperList>
        </Stepper>
      </Sample>
      <Sample id="select/closed"><Select defaultValue="a"><SelectTrigger aria-label={words.name} className="w-full" /><SelectContent><SelectItem value="a">{words.running}</SelectItem></SelectContent></Select><Select disabled><SelectTrigger aria-label={words.edit} placeholder={words.name} className="w-full" /><SelectContent><SelectItem value="a">{words.running}</SelectItem></SelectContent></Select></Sample>
      <Sample id="select/open" open><Select defaultValue="a"><SelectTrigger aria-label={words.name} className="w-full" /><SelectContent><SelectItem value="a">{words.running}</SelectItem><SelectItem value="b">{words.long}</SelectItem><SelectItem value="c" disabled>{words.stopped}</SelectItem></SelectContent></Select></Sample>
      <Sample id="menu/open" open><DropdownMenu><DropdownTrigger render={<Button variant="secondary">{words.more}</Button>} /><DropdownContent align="start"><MenuItem index={0} label={words.edit} /><MenuItem index={1} label={words.stopped} disabled /><DropdownSeparator /><MenuItem index={2} label={words.remove} /></DropdownContent></DropdownMenu></Sample>
      <Sample id="popover/open" open><Popover><PopoverTrigger render={<Button variant="secondary">{words.more}</Button>} /><PopoverContent>{words.hint}</PopoverContent></Popover></Sample>
      <Sample id="tooltip/open" focus><Tooltip content={words.hint}><Button variant="secondary">{words.more}</Button></Tooltip></Sample>
      <Sample id="dialog/open" open>
        <Dialog><DialogTrigger render={<Button variant="secondary">{words.title}</Button>} />
          <DialogContent><DialogHeader><DialogTitle>{words.title}</DialogTitle><DialogDescription>{words.hint}</DialogDescription></DialogHeader>
            <Field><FieldLabel>{words.name}</FieldLabel><Input /></Field>
            <DialogFooter><DialogClose render={<Button variant="secondary">{words.cancel}</Button>} /><Button variant="primary">{words.save}</Button></DialogFooter></DialogContent></Dialog>
      </Sample>
      <Sample id="toast/open" open><Button variant="secondary" onClick={() => { toast.success(words.save, { duration: 60000 }); toast.error(words.failed, { duration: 60000 }); }}>{words.save}</Button></Sample>
      <Sample id="tabs/pill" width={460}><TabsSample variant="pill" /></Sample>
      <Sample id="tabs/underline" width={460}><TabsSample variant="underline" /></Sample>
      <Sample id="accordion/states" width={460}><div style={full}><Accordion defaultValue="a"><AccordionItem value="a" index={0}><AccordionTrigger>{words.more}</AccordionTrigger><AccordionContent>{words.hint}</AccordionContent></AccordionItem><AccordionItem value="b" index={1}><AccordionTrigger>{words.edit}</AccordionTrigger><AccordionContent>{words.hint}</AccordionContent></AccordionItem></Accordion></div></Sample>
      <Sample id="notice/tones" width={460}>{(["info", "warning", "danger"] as const).map((tone) => <div key={tone} style={full}><Notice tone={tone} title={words.failed}>{words.long}</Notice></div>)}</Sample>
      <Sample id="table/rows" width={700}>
        <div style={full}><Table><TableHeader><TableRow><TableHead>{words.name}</TableHead><TableHead>{words.running}</TableHead><TableHead>{words.more}</TableHead></TableRow></TableHeader>
          <TableBody>{[0, 1, 2].map((i) => <TableRow key={i} index={i}><TableCell>{i === 1 ? words.long : `node-${i}`}</TableCell><TableCell><Badge status="success" size="sm">{words.running}</Badge></TableCell><TableCell><Button size="sm" variant="ghost">{words.edit}</Button></TableCell></TableRow>)}</TableBody></Table></div>
      </Sample>
      <Sample id="metric-card/value"><MetricCard label={words.running} value="1,204" /></Sample>
      <Sample id="container/body" width={460}><div style={full}><Container><ContainerHeader>{words.title}</ContainerHeader><ContainerBody>{words.hint}</ContainerBody></Container></div></Sample>
      <Sample id="detail-list/rows" width={460}><div style={full}><DetailList><DetailListItem><DetailListLabel>{words.name}</DetailListLabel><DetailListValue>{words.long}</DetailListValue></DetailListItem></DetailList></div></Sample>
      <Sample id="empty/text"><Empty reason="first-use"><EmptyHeader><EmptyTitle>{words.empty}</EmptyTitle><EmptyDescription>{words.hint}</EmptyDescription></EmptyHeader></Empty></Sample>
      <Sample id="skeleton/line"><Skeleton style={{ width: 200, height: 16 }} /></Sample>
      <MoreSamples />
      <KitSamples />
      {business && <business.OptionSamples />}
      <FeedbackHost />
    </main>
  );
}

document.documentElement.lang = language;
await loadConsoleLanguage(language);
await i18n.changeLanguage(language);
// Older comparison trees may not have these business components.
const business = import.meta.env.MODE === "popup" ? await import("./options") : null;
business?.installOptionData();
createRoot(document.getElementById("root")!).render(<Gallery />);
