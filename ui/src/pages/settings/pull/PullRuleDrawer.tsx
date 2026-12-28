import { TableAction } from "@/components/resourceTable/TableAction";
import { useRef, useState } from "react";
import { useForm } from "react-hook-form";
import { useTranslation } from "react-i18next";
import { api, type PullSourceRule } from "../../../api";
import { parseRequirementPicks, requirementPicks, validateRequirementPicks } from "../../../nodes/nodeRequirements";
import { OutboundHostAccess, useOutboundHostAccess } from "../../../components/OutboundHostAccess";
import { Button } from "../../../components/ui/button";
import { Input } from "../../../components/ui/input";
import { RadioGroup, RadioGroupItem } from "../../../components/ui/radio-group";
import { Switch } from "../../../ui-kit/Switch";
import { AutoTextarea } from "../../../ui-kit/AutoTextarea";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { FormField } from "../../../ui-kit/form/FormField";
import { Notice } from "../../../ui-kit/Notice";
import { SideDrawer } from "../../../ui-kit/SideDrawer";
import NodeRequirementsSelect from "./NodeRequirementsSelect";
import PullRuleTest from "./PullRuleTest";
import { CheckboxField, GroupField, onEnter, showPullError, useSingleRun } from "./pullForm";
import { moved } from "./pullFormat";

/** Fields carry the server's own names, so a refusal finds its field. */
interface RuleDraft {
  kind: PullSourceRule["kind"];
  match: string;
  endpoints: string[];
  allow_upstream: boolean;
  requirements: string[];
  /** null until chosen: a new site rule without node requirements also serves the management node. */
  control_plane: boolean | null;
  note: string;
}
const RULE_FIELDS = ["match", "endpoints", "allow_upstream", "requirements", "note"] as const;

/**
 * PullRuleDrawer creates or edits one pull source rule: which images it
 * covers (match), the alternative addresses to try first and in what order,
 * whether the image's own registry stays as the last resort, and which nodes
 * it applies to. A rule is either an image rule (matches registries) or a
 * model site rule (matches an http(s) site root); the type is chosen when the
 * rule is created and fixed afterwards, and only site rules can also serve
 * the management node (control_plane). What the server refuses comes back as a product error and is
 * shown at the field it belongs to.
 */
export default function PullRuleDrawer({
  rule,
  onClose,
  onSaved,
}: {
  rule: PullSourceRule | null;
  onClose: () => void;
  onSaved: () => void;
}) {
  const { t } = useTranslation("settings");
  const { t: tNodes } = useTranslation("nodes");
  const { t: tCommon } = useTranslation("common");
  const form = useForm<RuleDraft>({
    shouldFocusError: false,
    defaultValues: {
      kind: rule?.kind ?? "image",
      match: rule?.match ?? "",
      endpoints: rule?.endpoints?.length ? rule.endpoints : [""],
      allow_upstream: rule?.allow_upstream ?? true,
      requirements: requirementPicks(rule?.node_requirements),
      control_plane: rule ? rule.control_plane : null,
      note: rule?.note ?? "",
    },
  });
  const once = useSingleRun();
  const saving = form.formState.isSubmitting;
  // Only an address added here takes the focus, not the ones the drawer opens with.
  const [added, setAdded] = useState<number | null>(null);
  const addButton = useRef<HTMLButtonElement>(null);

  const draft = form.watch();
  const site = draft.kind === "url";
  const servesManagement = (values: Pick<RuleDraft, "control_plane" | "requirements">) => values.control_plane ?? values.requirements.length === 0;
  const controlPlane = servesManagement(draft);
  const outboundAccess = useOutboundHostAccess([...draft.endpoints, ...(draft.allow_upstream ? [draft.match] : [])], site && controlPlane);
  const suffix = site ? "Url" : "";

  const save = () => once(form.handleSubmit(async (values) => {
    const body = {
      match: values.match.trim(),
      endpoints: values.endpoints.map((item) => item.trim()).filter(Boolean),
      allow_upstream: values.allow_upstream,
      note: values.note.trim(),
      node_requirements: parseRequirementPicks(values.requirements).requirements,
      ...(values.kind === "url" ? { control_plane: servesManagement(values) } : {}),
    };
    try {
      await outboundAccess.authorize();
      if (rule) await api.updatePullSourceRule(rule.id, body);
      else await api.createPullSourceRule(body);
      onSaved();
    } catch (err) {
      showPullError(form, values.kind === "url" ? [...RULE_FIELDS, "control_plane"] : RULE_FIELDS, t, tCommon, err);
    }
  }, (errors) => {
    if (errors.requirements) form.setFocus("requirements");
  }));
  const enter = onEnter(() => void save());

  return (
    <SideDrawer
      open
      width={560}
      busy={saving}
      title={rule ? t("pull.rules.editTitle") : t("pull.rules.newTitle")}
      onClose={onClose}
      footer={
        <>
          <Button variant="ghost" onClick={onClose} disabled={saving}>{t("pull.action.cancel")}</Button>
          <Button loading={saving} onClick={() => void save()}>{t("pull.action.save")}</Button>
        </>
      }
    >
      <form noValidate className="flex flex-col gap-4" onSubmit={(event) => event.preventDefault()}>
        <FormField control={form.control} name="kind" label={t("pull.rules.type")} description={t("pull.rules.typeHelp")}>
          {(field) => (
            <RadioGroup aria-label={t("pull.rules.type")} aria-describedby={field["aria-describedby"]} value={field.value} disabled={Boolean(rule)} onValueChange={field.onChange} className="flex flex-wrap gap-x-6 gap-y-2">
              {[
                { value: "image", label: t("pull.rules.kindImage") },
                { value: "url", label: t("pull.rules.kindUrl") },
              ].map((option) => (
                <label key={option.value} className={`inline-flex items-center gap-2 text-body ${rule ? "cursor-not-allowed text-fg-muted" : "cursor-pointer text-fg-default"}`}>
                  <RadioGroupItem value={option.value} aria-label={option.label} disabled={Boolean(rule)} />
                  {option.label}
                </label>
              ))}
            </RadioGroup>
          )}
        </FormField>

        <FormField control={form.control} name="match" label={t("pull.rules.match")} description={t(`pull.rules.matchHelp${suffix}`)}>
          {(field) => <Input {...field} autoFocus autoComplete="off" placeholder={t(`pull.rules.matchPlaceholder${suffix}`)} onKeyDown={enter} />}
        </FormField>

        <GroupField control={form.control} name="endpoints" label={t("pull.rules.endpoints")} description={t(`pull.rules.endpointsHelp${suffix}`)}>
          {(field) => (
            <div className="flex flex-col gap-2">
              {field.value.map((endpoint, index) => (
                <div key={index} className="flex items-center gap-1">
                  <Input
                    ref={index === 0 ? field.ref : undefined}
                    className="min-w-0 flex-1"
                    aria-label={t("pull.rules.endpointN", { n: index + 1 })}
                    aria-invalid={field["aria-invalid"]}
                    aria-describedby={field["aria-describedby"]}
                    autoComplete="off"
                    autoFocus={added === index}
                    value={endpoint}
                    placeholder={t(`pull.rules.endpointPlaceholder${suffix}`)}
                    onChange={(event) => field.onChange(field.value.map((item, i) => (i === index ? event.target.value : item)))}
                    onKeyDown={enter}
                  />
                  <TableAction icon="up" label={t("pull.rules.endpointUp", { n: index + 1 })} disabled={index === 0} hint={index === 0 ? t("firstRow") : undefined} onClick={() => field.onChange(moved(field.value, index, -1))} />
                  <TableAction icon="down" label={t("pull.rules.endpointDown", { n: index + 1 })} disabled={index === field.value.length - 1} hint={index === field.value.length - 1 ? t("lastRow") : undefined} onClick={() => field.onChange(moved(field.value, index, 1))} />
                  <Button
                    variant="tertiary"
                    iconOnly
                    aria-label={t("pull.rules.endpointRemove", { n: index + 1 })}
                    onClick={() => {
                      field.onChange(field.value.filter((_, i) => i !== index));
                      // The last row's button goes with it; the keyboard stays in the drawer.
                      if (index === field.value.length - 1) addButton.current?.focus();
                    }}
                  >
                    <ConsoleIcon.close size={16} />
                  </Button>
                </div>
              ))}
              <Button
                ref={addButton}
                variant="tertiary"
                className="self-start"
                leadingIcon={ConsoleIcon.add}
                onClick={() => { setAdded(field.value.length); field.onChange([...field.value, ""]); }}
              >
                {t("pull.rules.addEndpoint")}
              </Button>
            </div>
          )}
        </GroupField>

        <FormField control={form.control} name="allow_upstream" label={t("pull.rules.allowUpstream")}>
          {(field) => (
            <>
              <div className="flex items-center gap-2">
                <Switch id={field.id} inputRef={field.ref} label={t("pull.rules.allowUpstream")} labelVisibility="sr-only" checked={field.value} onCheckedChange={field.onChange} />
                <span className="text-body text-fg-muted">{t("pull.rules.allowUpstreamHelp")}</span>
              </div>
              {!field.value && <Notice tone="warning" title={t("pull.rules.noUpstreamWarning")} />}
            </>
          )}
        </FormField>

        <FormField
          control={form.control}
          name="requirements"
          label={t("pull.rules.nodes")}
          description={t("pull.rules.nodesHelp")}
          rules={{ validate: (picks) => validateRequirementPicks(picks, tNodes) }}
        >
          {({ id, ref, value, ...field }) => (
            <NodeRequirementsSelect ref={ref} id={id} ariaLabel={t("pull.rules.nodes")} value={value}
              onChange={(next) => form.setValue("requirements", next, { shouldDirty: true, shouldValidate: true })}
              aria-invalid={field["aria-invalid"]} aria-describedby={field["aria-describedby"]} />
          )}
        </FormField>

        {site && <CheckboxField control={form.control} name="control_plane" label={t("pull.rules.controlPlane")} description={t("pull.rules.controlPlaneHelp")} checked={controlPlane} />}
        <OutboundHostAccess access={outboundAccess} />

        <FormField control={form.control} name="note" label={t("pull.rules.note")}>
          {(field) => <AutoTextarea {...field} minRows={2} maxRows={6} placeholder={t("pull.rules.notePlaceholder")} />}
        </FormField>

        {site && controlPlane && <p className="text-body text-fg-muted">{t("pull.rules.managementTestScope")}</p>}
        {site && <PullRuleTest match={draft.match} endpoints={draft.endpoints} allowUpstream={draft.allow_upstream} />}

        <p className="text-body text-fg-muted">{t("pull.rules.docsHint")}</p>
        {form.formState.errors.root && <Notice tone="danger" title={form.formState.errors.root.message} />}
      </form>
    </SideDrawer>
  );
}
