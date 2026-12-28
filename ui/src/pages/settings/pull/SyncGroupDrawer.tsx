import { useRef } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { api, type SyncGroup } from "../../../api";
import { parseRequirementPicks, requirementPicks, validateRequirementPicks } from "../../../nodes/nodeRequirements";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { Switch } from "../../../ui-kit/Switch";
import { FormField } from "../../../ui-kit/form/FormField";
import { formSubmit } from "../../../ui-kit/form/submit";
import { Notice } from "../../../ui-kit/Notice";
import { NumberInput } from "../../../ui-kit/NumberInput";
import { SideDrawer } from "../../../ui-kit/SideDrawer";
import NodeRequirementsSelect from "./NodeRequirementsSelect";
import { GroupField, onEnter, showPullError, useSingleRun } from "./pullForm";
import { kibToMiB, miBToKiB } from "./pullFormat";

/** Fields carry the server's own names, so a refusal finds its field. */
interface GroupDraft {
  name: string;
  requirements: string[];
  limited: boolean;
  /** MB/s, as the form shows it. */
  rate_limit: number | null;
}
const FORM_FIELDS = ["name", "requirements", "rate_limit"] as const;

// Keep focus on the limit without letting the browser step it on scroll.
function keepRate(event: WheelEvent) {
  event.preventDefault();
  event.stopPropagation();
}

/**
 * SyncGroupDrawer creates or edits a sync group: the nodes that copy images
 * and models from one another (a label selector) and an optional rate limit
 * for those copies. The form speaks MB/s; the API stores KiB/s.
 */
export default function SyncGroupDrawer({
  group,
  onClose,
  onSaved,
}: {
  group: SyncGroup | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tNodes } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const root = useRef<HTMLFormElement>(null);
  const form = useForm<GroupDraft>({
    shouldFocusError: false,
    defaultValues: {
      name: group?.name ?? "",
      requirements: requirementPicks(group?.node_requirements),
      limited: (group?.rate_limit_kib_s ?? 0) > 0,
      rate_limit: group && group.rate_limit_kib_s > 0 ? kibToMiB(group.rate_limit_kib_s) : null,
    },
  });
  const once = useSingleRun();
  const saving = form.formState.isSubmitting;
  const limited = form.watch("limited");

  const save = () => once(formSubmit(form, () => root.current, async ({ name, requirements, limited, rate_limit: rate }) => {
    const body = {
      name: name.trim(),
      node_requirements: parseRequirementPicks(requirements).requirements,
      // An untouched limit goes back exactly as stored: the form shows MB/s rounded to two places.
      rate_limit_kib_s: limited && rate ? (group && rate === kibToMiB(group.rate_limit_kib_s) ? group.rate_limit_kib_s : miBToKiB(rate)) : 0,
    };
    try {
      if (group) await api.updateSyncGroup(group.id, body);
      else await api.createSyncGroup(body);
      onSaved();
    } catch (err) {
      showPullError(form, FORM_FIELDS, t, tCommon, err);
    }
  }, (errors) => {
    if (errors.requirements) form.setFocus("requirements");
    else if (errors.rate_limit) form.setFocus("rate_limit");
  }));

  return (
    <SideDrawer
      open
      width={520}
      busy={saving}
      title={group ? t("pull.groups.editTitle") : t("pull.groups.newTitle")}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={saving}>{t("pull.action.cancel")}</Button>
          <Button loading={saving} onClick={() => void save()}>{t("pull.action.save")}</Button>
        </>
      }
    >
      <form ref={root} noValidate className="flex flex-col gap-4" onSubmit={(event) => event.preventDefault()}>
        <FormField control={form.control} name="name" label={t("pull.groups.name")}>
          {(field) => <Input {...field} autoFocus autoComplete="off" onKeyDown={onEnter(() => void save())} />}
        </FormField>
        <FormField
          control={form.control}
          name="requirements"
          label={t("pull.groups.selector")}
          description={t("pull.groups.selectorHelp")}
          rules={{ validate: (picks) => validateRequirementPicks(picks, tNodes) }}
        >
          {({ id, ref, value, ...field }) => (
            <NodeRequirementsSelect ref={ref} id={id} ariaLabel={t("pull.groups.selector")} value={value}
              onChange={(next) => form.setValue("requirements", next, { shouldDirty: true, shouldValidate: true })}
              aria-invalid={field["aria-invalid"]} aria-describedby={field["aria-describedby"]} />
          )}
        </FormField>
        <GroupField
          control={form.control}
          name="rate_limit"
          label={t("pull.groups.rateLimit")}
          description={t("pull.groups.rateHelp")}
          rules={{ validate: (rate, draft) => !draft.limited || (rate != null && rate > 0) || t("pull.groups.rateRequired") }}
        >
          {(field) => (
            <div className="flex flex-wrap items-center gap-2">
              <Switch
                label={t("pull.groups.rateLimit")}
                labelVisibility="sr-only"
                checked={limited}
                onCheckedChange={(on) => { form.setValue("limited", on); if (!on) form.clearErrors("rate_limit"); }}
              />
              <NumberInput {...field}
                onFocus={(event) => event.currentTarget.addEventListener("wheel", keepRate, { passive: false })}
                onBlur={(event) => { event.currentTarget.removeEventListener("wheel", keepRate); field.onBlur(); }}
                aria-label={t("pull.groups.rateValue")} step={10} unit={t("pull.groups.rateUnit")} className="w-44" disabled={!limited} onKeyDown={onEnter(() => void save())} />
            </div>
          )}
        </GroupField>
        {form.formState.errors.root && <Notice tone="danger" title={form.formState.errors.root.message} />}
      </form>
    </SideDrawer>
  );
}
