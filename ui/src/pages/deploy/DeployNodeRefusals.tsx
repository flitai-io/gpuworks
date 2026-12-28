import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../../components/ui/accordion";
import { Alert } from "../../pages/DeploymentControls";
import { useTranslation } from "react-i18next";
import { nodeConditionSummary, type NodeRefusal } from "./deployPlacementRefusal";
import ModelDiskRegistrationLink from "./ModelDiskRegistrationLink";

const SHOWN = 5;
function RefusalList({ items }: { items: NodeRefusal[] }) {
  return <ul className="deploy-node-refusals" style={{ margin: 0, paddingInlineStart: 18 }}>
    {items.map((item) => <li key={item.uuid}><strong>{item.name}</strong>{item.reason ? `: ${item.reason}` : ""}{item.modelId && <> <ModelDiskRegistrationLink modelId={item.modelId} /></>}</li>)}
  </ul>;
}

export default function DeployNodeRefusals({ refusals, conditions, templateModelId }: {
  refusals: NodeRefusal[];
  templateModelId?: string;
  conditions: ReturnType<typeof nodeConditionSummary>;
}) {
  const { t } = useTranslation("deploy");
  const matches = new Set(conditions?.matched.map((node) => node.uuid));
  const matched = refusals.filter((node) => matches.has(node.uuid));
  const primary = matched.length ? matched : refusals;
  const others = matched.length ? refusals.filter((node) => !matches.has(node.uuid)) : [];
  const more = primary.slice(SHOWN);
  return <Alert
    type="warning"
    showIcon
    message={t("workbench.node.noNodeFits")}
    description={<>
    {conditions && <p style={{ marginBottom: 8 }}>
      {t(conditions.matched.length === 0 ? "workbench.node.conditionsEmpty"
        : conditions.hardwareOnly ? "workbench.node.conditionsHardwareRejected" : "workbench.node.conditionsFurtherRejected")}
    </p>}
    {templateModelId && primary.some((node) => node.templateMismatch) && <p style={{ marginBottom: 8 }}>
      {t("workbench.node.templateMismatch")}{" "}
      <a href={"/inference-templates/" + templateModelId.split("/").map(encodeURIComponent).join("/")} target="_blank" rel="noopener noreferrer">{t("workbench.node.chooseAnotherSpec")}</a>
    </p>}
    <RefusalList items={primary.slice(0, SHOWN)} />
    {(more.length > 0 || others.length > 0) && <Accordion type="multiple">{[
      ...(more.length ? [{ key: "more", label: t("workbench.node.moreRefused", { count: more.length }), children: <RefusalList items={more} /> }] : []),
      ...(others.length ? [{ key: "others", label: t("workbench.node.otherRefused", { count: others.length }), children: <RefusalList items={others} /> }] : []),
    ].map(item => <AccordionItem key={item.key} value={item.key}><AccordionTrigger>{item.label}</AccordionTrigger><AccordionContent>{item.children}</AccordionContent></AccordionItem>)}</Accordion>}
  </>}
  />;
}
