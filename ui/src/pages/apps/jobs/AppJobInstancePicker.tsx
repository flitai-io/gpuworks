import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "../../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../../components/ui/dialog";
import { OptionSelect } from "../../../ui-kit/OptionSelect";
import type { AppInstance } from "../../../appsApi";

/**
 * AppJobInstancePicker asks which instance a job runs against, when the app
 * has several: a run uses that instance's data, and its results show there.
 * Only instances the server lets run jobs (run_jobs) are offered.
 */
export default function AppJobInstancePicker({ jobTitle, instances, onClose, onPick }: {
  jobTitle: string;
  instances: AppInstance[];
  onClose: () => void;
  onPick: (instance: AppInstance) => void;
}) {
  const { t } = useTranslation("appJobs");
  const { t: tCommon } = useTranslation("common");
  const id = useId();
  const [chosen, setChosen] = useState<string>(instances[0]?.id);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    const instance = instances.find((item) => item.id === chosen);
    if (instance) onPick(instance);
  };
  return (
    <Dialog open onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent closeButtonLabel={tCommon("actions.close")} style={{ width: "min(440px, calc(100vw - 32px))", maxWidth: "calc(100vw - 32px)" }}>
        <DialogHeader><DialogTitle>{t("pickInstance.title", { job: jobTitle })}</DialogTitle></DialogHeader>
        <form noValidate onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-1.5">
            <label htmlFor={id} className="font-medium">{t("pickInstance.instance")}</label>
            <OptionSelect id={id} value={chosen} onChange={(value) => setChosen(value)}
              options={instances.map((item) => ({ value: item.id, label: `${item.name} · ${item.node_name || item.node_uuid}` }))} />
          </div>
          <DialogFooter>
            <Button variant="ghost" onClick={onClose}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" disabled={!chosen}>{t("pickInstance.next")}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
