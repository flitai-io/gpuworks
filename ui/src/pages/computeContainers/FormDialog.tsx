import { useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { FieldValues, SubmitHandler, UseFormReturn } from "react-hook-form";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Button } from "../../components/ui/button";
import { formSubmit } from "../../ui-kit/form/submit";
import { Notice } from "../../ui-kit/Notice";
import { apiErrorText } from "../../apiError";

/**
 * A small dialog that sends one form. A refusal stays in the dialog in the
 * reader's words, so the values can be corrected; success closes it. Mounted
 * while open, so each opening starts from the form's defaults.
 */
export default function FormDialog<T extends FieldValues>({ title, submitLabel, form, onSubmit, onClose, children }: {
  title: string;
  submitLabel: string;
  form: UseFormReturn<T>;
  onSubmit: (values: T) => Promise<unknown>;
  onClose: () => void;
  children: ReactNode;
}) {
  const { t: tCommon } = useTranslation("common");
  const ref = useRef<HTMLFormElement>(null);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const submit: SubmitHandler<T> = async (values) => {
    setSubmitting(true);
    setError(null);
    try {
      await onSubmit(values);
      onClose();
    } catch (cause) {
      setError(apiErrorText(tCommon, cause));
    } finally {
      setSubmitting(false);
    }
  };
  return (
    <Dialog open onOpenChange={(next) => { if (!next && !submitting) onClose(); }} disablePointerDismissal>
      <DialogContent nestedBackdrop closeButtonLabel={tCommon("actions.close")} closeButtonDisabled={submitting} className="flex flex-col" style={{ width: "min(480px, calc(100vw - 32px))" }}>
        <DialogHeader><DialogTitle>{title}</DialogTitle></DialogHeader>
        <form ref={ref} noValidate className="flex min-h-0 flex-col gap-4" onSubmit={(event) => {
          // Opened from a field of another form, that form is not sent with it.
          event.stopPropagation();
          void formSubmit(form, () => ref.current, submit)(event);
        }}>
          <div className="relative flex min-h-0 flex-col gap-4 overflow-auto p-1">
            {children}
            {error && <Notice tone="danger" role="alert" title={error} />}
          </div>
          <DialogFooter>
            <Button type="button" variant="ghost" disabled={submitting} onClick={onClose}>{tCommon("actions.cancel")}</Button>
            <Button type="submit" variant="primary" loading={submitting}>{submitLabel}</Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
