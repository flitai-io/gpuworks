import { useTranslation } from "react-i18next";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Button } from "../../components/ui/button";
import StartOptionButtons from "./StartOptionButtons";
import type { ContainerActions } from "./useContainerActions";

export default function StartRefusedDialog({ actions }: { actions: ContainerActions }) {
  const { t } = useTranslation("computeContainers");
  const { t: tCommon } = useTranslation("common");
  const { refused } = actions;
  return (
    <Dialog open={!!refused} onOpenChange={(next) => { if (!next) actions.dismiss(); }}>
      {refused && (
        <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")}>
          <DialogHeader><DialogTitle>{t("startOptions.title")}</DialogTitle></DialogHeader>
          <p>{refused.reason}</p>
          <StartOptionButtons options={refused.options} disabled={actions.pending !== null} onChoose={(option) => void actions.chooseOption(option)} />
          <DialogFooter><Button variant="ghost" onClick={actions.dismiss}>{tCommon("actions.cancel")}</Button></DialogFooter>
        </DialogContent>
      )}
    </Dialog>
  );
}
