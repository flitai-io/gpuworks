import { useEffect, useId, useState } from "react";
import { useTranslation } from "react-i18next";
import { Button } from "./ui/button";
import { Checkbox } from "./ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "./ui/dialog";
import { RadioGroup, RadioGroupItem } from "./ui/radio-group";

/** What the engine does with the requests it is still serving when told to sleep. */
export type SleepMode = "wait" | "abort";

export const defaultSleepMode: SleepMode = "wait";

/**
 * Asks how in-flight requests should be treated before a sleep order is sent.
 * `wait` lets them finish and only queues new ones; `abort` cuts them off.
 * vLLM's third mode (`keep`, freeze and resume) is built for RL loops that sleep
 * for seconds and is deliberately not offered.
 *
 * Given wakeOnRequest (the server's default for the deployment), it also asks
 * whether a request wakes the sleeper again; without it, the order leaves
 * that to the server's default for each deployment.
 */
export default function SleepModeDialog({ open, level, onConfirm, onCancel, confirming = false, wakeOnRequest }: {
  open: boolean;
  level: 1 | 2;
  onConfirm: (mode: SleepMode, wakeOnRequest?: boolean) => void;
  onCancel: () => void;
  confirming?: boolean;
  wakeOnRequest?: boolean;
}) {
  const { t } = useTranslation("deployments");
  const { t: tCommon } = useTranslation("common");
  const id = useId();
  const [mode, setMode] = useState<SleepMode>(defaultSleepMode);
  const [wakes, setWakes] = useState<boolean | undefined>(undefined);
  // Finishing requests and the server's default until the operator chooses, each time the dialog opens.
  useEffect(() => { if (open) { setMode(defaultSleepMode); setWakes(undefined); } }, [open]);
  const chosenWakes = wakes ?? wakeOnRequest;
  const choices = [
    { value: "wait", name: t("sleepMode.wait"), detail: t("sleepMode.waitDetail") },
    { value: "abort", name: t("sleepMode.abort"), detail: t("sleepMode.abortDetail") },
  ];
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next && !confirming) onCancel(); }}>
      <DialogContent nestedBackdrop size="lg" closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={confirming}>
        <DialogHeader><DialogTitle>{level === 2 ? t("sleepMode.titleDeep") : t("sleepMode.titleQuick")}</DialogTitle></DialogHeader>
        <div className="flex flex-col gap-3 text-body">
          <p id={`${id}-intro`} className="m-0 text-fg-muted">{t("sleepMode.intro")}</p>
          <RadioGroup disabled={confirming} aria-labelledby={`${id}-intro`} value={mode} onValueChange={(value) => setMode(value as SleepMode)}>
            {choices.map((choice) => (
              <label key={choice.value} className="flex cursor-pointer items-start gap-2">
                <RadioGroupItem disabled={confirming} value={choice.value} className="mt-0.5" aria-labelledby={`${id}-${choice.value}`} aria-describedby={`${id}-${choice.value}-detail`} />
                <span className="min-w-0">
                  <span id={`${id}-${choice.value}`} className="block font-medium text-fg-default">{choice.name}</span>
                  <span id={`${id}-${choice.value}-detail`} className="block text-fg-muted">{choice.detail}</span>
                </span>
              </label>
            ))}
          </RadioGroup>
          {wakeOnRequest !== undefined && (
            <label className="flex cursor-pointer items-start gap-2">
              <Checkbox className="mt-0.5" disabled={confirming} checked={chosenWakes} onCheckedChange={(checked) => setWakes(checked === true)} aria-labelledby={`${id}-wake`} aria-describedby={`${id}-wake-detail`} />
              <span className="min-w-0">
                <span id={`${id}-wake`} className="block font-medium text-fg-default">{t("sleepMode.wakeOnRequest")}</span>
                <span id={`${id}-wake-detail`} className="block text-fg-muted">{chosenWakes ? t("sleepMode.wakeOnRequestOn") : t("sleepMode.wakeOnRequestOff")}</span>
              </span>
            </label>
          )}
        </div>
        <DialogFooter>
          <Button variant="ghost" disabled={confirming} onClick={onCancel}>{t("sleepMode.cancel")}</Button>
          <Button loading={confirming} onClick={() => onConfirm(mode, chosenWakes)}>{t("sleepMode.confirm")}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
