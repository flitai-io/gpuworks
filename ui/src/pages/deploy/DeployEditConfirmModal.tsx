import { FramedTable } from "../../ui-kit/FramedTable";
import { TableHeader, TableBody, TableRow, TableHead, TableCell } from "../../components/ui/table";
import { Dialog, DialogContent, DialogHeader, DialogTitle, DialogFooter } from "../../components/ui/dialog";
import { Button } from "../../components/ui/button";
import { Alert, Checkbox } from "../../pages/DeploymentControls";
import { Badge } from "../../components/ui/badge";
import { RadioGroupItem, RadioGroup } from "../../components/ui/radio-group";
import { useState } from "react";
import { useTranslation } from "react-i18next";
import type { DeploymentChange, DeploymentEditApply } from "../../api";
import { APIError, apiErrorText } from "../../apiError";
import { Notice } from "../../ui-kit/Notice";
import type { EditChoice, EditReview } from "./useDeployEditSubmit";

// The way an edit reaches the instances, as the radio group offers it: the
// server's apply options, and waking a sleeping deployment, which the server
// answers with apply all plus wake.
type Selection = DeploymentEditApply | "wake";

const MASK = "••••";
const NONE = "—";

function shown(change: DeploymentChange, value: string): string {
  if (change.masked) return MASK;
  if (value === "") return NONE;
  const text = value.trim();
  if (!text.startsWith("{") && !text.startsWith("[")) return value;
  try {
    JSON.parse(value);
  } catch {
    return value;
  }

  // Only replace layout whitespace. Parsing and reserializing could round
  // large integers or discard duplicate keys in a parameter's JSON text.
  let depth = 0;
  const newline = () => "\n" + "  ".repeat(depth);
  return text.replace(/"(?:[^"\\]|\\.)*"|\{\s*\}|\[\s*\]|[[\]{},:]|\s+/g, (token) => {
    switch (token) {
      case "{": case "[":
        depth++;
        return token + newline();
      case "}": case "]":
        depth--;
        return newline() + token;
      case ",": return "," + newline();
      case ":": return ": ";
      default: return token.startsWith('"') ? token : token.replace(/\s+/g, "");
    }
  });
}

function choiceOf(selection: Selection, start: boolean): EditChoice {
  if (selection === "wake") return { apply: "all", wake: true };
  return { apply: selection, ...(start ? { start: true } : {}) };
}

// okKey names the button by the chosen way to reach the instances, "none"
// when the plan offers no choice.
function okKey(selection: Selection, start: boolean): string {
  if (selection === "rolling") return "edit.ok.rolling";
  if (selection === "all") return "edit.ok.all";
  if (selection === "wake") return "edit.ok.wake";
  return start ? "edit.ok.startSave" : "edit.ok.save";
}

// DeployEditConfirmModal is the last step of an edit: what the server will
// change (each field with its old and new value, and whether it takes effect
// at once or with replacement instances), how the change reaches the running
// instances, and the buttons that commit it. An error the save met stays here
// beside the choice that met it; a deployment that moved on offers a reload
// that keeps the deployer's edits. It is mounted while a review is open and
// leaves with it.
export default function DeployEditConfirmModal({
  review,
  saving,
  reloading,
  onCancel,
  onSave,
  onReload,
}: {
  review: EditReview;
  saving: boolean;
  reloading: boolean;
  onCancel: () => void;
  onSave: (choice: EditChoice) => void;
  onReload: () => void;
}) {
  const { t } = useTranslation("deploy");
  const { t: tCommon } = useTranslation("common");
  const plan = review.plan;
  const [selection, setSelection] = useState<Selection>(plan?.default_apply ?? "none");
  const [start, setStart] = useState(false);


  const conflict = review.error instanceof APIError && review.error.code === "DEPLOYMENT_CHANGED";
  const options: Selection[] = plan
    ? [...plan.apply_options, ...(plan.can_wake ? (["wake"] as const) : [])]
    : [];
  // The server offers a choice only when the edit can reach the instances in
  // more than one way, including replacing instances that still run an
  // earlier configuration (outdated_instances, shown as a count).
  const askApply = options.length > 0;
  const lagging = plan?.outdated_instances ?? 0;
  // With nothing changed there is nothing to save, unless the choice is to
  // replace instances.
  const nothingToDo = plan ? plan.changes.length === 0 && (!askApply || selection === "none") : true;
  return (
    <Dialog open={true} onOpenChange={next => { if (!next && !saving) onCancel(); }} disablePointerDismissal={saving}>
      <DialogContent nestedBackdrop className="flex flex-col"
        closeButtonLabel={t("common:actions.close")}
        closeButtonDisabled={saving}
        style={{ width: "min(72rem, calc(100vw - 2rem))", maxWidth: "calc(100vw - 2rem)" }}
      >
        <DialogHeader><DialogTitle>{t("edit.confirm.title")}</DialogTitle></DialogHeader>
        <div data-slot="dialog-body" className="relative min-h-0 flex-1 overflow-y-auto">
          <div className="grid gap-4">
      {review.error != null && (
        <Alert
          style={{ marginBottom: 12 }}
          type="error"
          showIcon
          message={conflict ? t("edit.confirm.conflict") : apiErrorText(tCommon, review.error)}
          description={conflict ? t("edit.confirm.conflictHelp") : undefined}
          action={
            conflict ? (
              <Button size="sm" loading={reloading} onClick={onReload} variant="tertiary">
                {t("edit.confirm.reload")}
              </Button>
            ) : undefined
          }
        />
      )}
      {plan && (
        <>
          {plan.changes.length === 0 ? (
            <p className="text-fg-muted">{t("edit.confirm.noChanges")}</p>
          ) : (
            <FramedTable className="deploy-edit-changes table-fixed">
              <TableHeader><TableRow>
                <TableHead className="w-[24%]">{t("edit.confirm.field")}</TableHead>
                <TableHead>{t("edit.confirm.from")}</TableHead>
                <TableHead>{t("edit.confirm.to")}</TableHead>
                <TableHead style={{ width: "var(--deploy-edit-layer-width)" }}>{t("edit.confirm.layer")}</TableHead>
              </TableRow></TableHeader>
              <TableBody>{plan.changes.map(change => (
                <TableRow key={change.field}>
                  <TableCell><code>{change.field.split(".").flatMap((part, index) => index === 0 ? [part] : [".", <wbr key={index} />, part])}</code></TableCell>
                  <TableCell><pre>{shown(change, change.from)}</pre></TableCell>
                  <TableCell><pre>{shown(change, change.to)}</pre></TableCell>
                  <TableCell><Badge className="deploy-edit-layer" size="sm" status={change.layer === "live" ? "success" : "warning"}>
                    {t(`edit.layer.${change.layer}`)}
                  </Badge></TableCell>
                </TableRow>
              ))}</TableBody>
            </FramedTable>
          )}
          {askApply && (
            <div style={{ marginTop: 16 }}>
              <strong>{t("edit.confirm.apply")}</strong>
              {plan.apply_note && (
                <Alert style={{ marginTop: 8 }} type="warning" showIcon message={t(`edit.applyNote.${plan.apply_note}`)} />
              )}
              {lagging > 0 && (
                <Notice className="mt-2" title={t("edit.confirm.outdated", { count: lagging })} />
              )}
              <RadioGroup
                style={{ display: "block", marginTop: 8 }}
                value={selection}
                onValueChange={(event) => setSelection(event as Selection)}
              >
                <div className="inline-flex flex-col gap-2">
                  {options.map((option) => (
                    <label key={option} className="inline-flex items-center gap-2"><RadioGroupItem data-value={option} value={option} />
                      {t(`edit.apply.${option}.label`)}
                      <span className="text-fg-muted"> — {t(`edit.apply.${option}.help`)}</span>
                    </label>
                  ))}
                </div>
              </RadioGroup>
            </div>
          )}
          {plan.can_start && selection !== "wake" && (
            <div className="mt-3"><Checkbox checked={start} onChange={(event) => setStart(event.target.checked)}>
              {t("edit.confirm.startAfter")}
            </Checkbox></div>
          )}
        </>
      )}
          </div>
        </div>
        <DialogFooter>
          <span className="inline-flex items-center gap-2">
          <Button onClick={onCancel} disabled={saving} variant="tertiary">
            {t("edit.confirm.cancel")}
          </Button>
          {plan && (
            <Button
              loading={saving}
              disabled={conflict || nothingToDo}
              onClick={() => onSave(askApply ? choiceOf(selection, start) : start ? { start: true } : {})}
              variant="primary"
            >
              {t(okKey(askApply ? selection : "none", start))}
            </Button>
          )}
        </span>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
