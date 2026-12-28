import { useEffect, useState } from "react";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../components/ui/dialog";
import { HelpTip } from "../ui-kit/HelpTip";
import { Tabs, TabsList, TabItem, TabPanel } from "../ui-kit/Tabs";

import { Button } from "../components/ui/button";
import { useTranslation } from "react-i18next";
import type { Deployment } from "../api";
import { useIsAdmin } from "../components/useIsAdmin";
import { useSchedules } from "./DeploymentSchedule";
import DeploymentInfoField, { DeploymentInfoList } from "./DeploymentInfoField";
import { policySections } from "./schedulingPolicySections";

export default function DeploymentSchedulingPolicy({ dep, onChanged }: { dep: Deployment; onChanged: () => void }) {
  if (dep.desired_state === "deleting") return null;
  return <PolicyCard dep={dep} onChanged={onChanged} />;
}

function PolicyCard({ dep, onChanged }: { dep: Deployment; onChanged: () => void }) {
  const { t } = useTranslation("deployments");
  const isAdmin = useIsAdmin();
  const schedules = useSchedules(dep.id);
  const [editing, setEditing] = useState(false);
  const [content, setContent] = useState<HTMLDivElement | null>(null);
  const [busy, setBusy] = useState(false);
  // The policy editors own their requests and expose pending actions through aria-busy.
  const isSaving = () => Boolean(content?.querySelector('[aria-busy="true"]'));
  useEffect(() => {
    if (!content) return;
    const element = content;
    const observer = new MutationObserver(() => setBusy(Boolean(element.querySelector('[aria-busy="true"]'))));
    observer.observe(element, { subtree: true, attributes: true, attributeFilter: ["aria-busy"], childList: true });
    return () => observer.disconnect();
  }, [content]);
  const [visited, setVisited] = useState<string[]>([]);
  const context = { dep, schedules, onChanged };
  const sections = policySections.filter((section) => section.visible(dep));
  const editButton = isAdmin && (
    <Button className="ms-1 align-middle" variant="tertiary" size="xs" aria-label={t("schedulingPolicy.edit")} onClick={() => { setVisited([sections[0].key]); setEditing(true); }}>
      {t("detail.edit")}
    </Button>
  );
  return (
    <section className="deployment-fields-column" aria-label={t("schedulingPolicy.title")}>
      <DeploymentInfoList>
        <DeploymentInfoField
          label={t("schedulingPolicy.title")}
          hint={<HelpTip content={t("schedulingPolicy.help")} label={t("schedulingPolicy.helpLabel")} />}
        >
            <div>
              {sections.map(section => t("schedulingPolicy.item", {
                label: t(section.summaryLabel ?? section.label),
                value: section.summary(t, context),
              })).join(t("schedulingPolicy.separator"))}
              {isAdmin && <>{" "}{editButton}</>}
            </div>
        </DeploymentInfoField>
      </DeploymentInfoList>
      {editing && (
        <Dialog open disablePointerDismissal={busy} onOpenChange={(open, event) => {
          if (!open && isSaving()) event.cancel();
          else if (!open) setEditing(false);
        }}>
          <DialogContent ref={setContent} nestedBackdrop closeButtonDisabled={busy} closeButtonLabel={t("common:actions.close")} className="flex flex-col" style={{ width: 720, maxWidth: "calc(100vw - 32px)" }}>
            <DialogHeader><DialogTitle>{t("schedulingPolicy.title")}</DialogTitle></DialogHeader>
            <Tabs defaultValue={sections[0]?.key}
              onValueChange={key => setVisited(keys => keys.includes(key) ? keys : [...keys, key])}
              variant="underline" className="min-h-0 overflow-auto">
              <TabsList aria-label={t("schedulingPolicy.title")}>
                {sections.map(section => <TabItem key={section.key} value={section.key} label={t(section.label)} />)}
              </TabsList>
              {sections.map(section => <TabPanel key={section.key} value={section.key} keepMounted={visited.includes(section.key)} className="pt-3">{section.render(context)}</TabPanel>)}
            </Tabs>
            <DialogFooter>
              <Button variant="tertiary" size="md" disabled={busy} onClick={() => { if (!isSaving()) setEditing(false); }}>{t("schedulingPolicy.close")}</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </section>
  );
}
