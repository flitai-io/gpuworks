import { HelpTip } from "../../../ui-kit/HelpTip";
import { forwardRef, useLayoutEffect, useMemo, useRef, useState, type AriaAttributes } from "react";
import { useTranslation } from "react-i18next";
import { parseRequirementPicks, requirementPicks } from "../../../nodes/nodeRequirements";
import { useNodeFacets } from "../../../nodes/useNodeFacets";
import { useNodeLabelOptions } from "../../../nodes/useNodeLabelOptions";
import { Button } from "../../../components/ui/button";
import { ConsoleIcon } from "../../../ui-kit/consoleIcons";
import { MultiSelect } from "../../../ui-kit/MultiSelect";
import { Notice } from "../../../ui-kit/Notice";

const SEPARATORS = [","];

/**
 * NodeRequirementsSelect edits a node selector: the labels a node must carry
 * (values of one key are alternatives, every key must hold). The choices are
 * the label values the fleet has - written labels and the platform's own
 * system labels (GET /nodes/facets) - and the count under the control is the
 * server's own match, so what the operator sees is what the rule will cover.
 * An empty selector means every node.
 *
 * The control keeps raw string picks (including incomplete entries) so invalid
 * text is never silently dropped; callers validate with validateRequirementPicks.
 */
const NodeRequirementsSelect = forwardRef<HTMLInputElement, {
  value: string[];
  onChange: (next: string[]) => void;
  id?: string;
  ariaLabel: string;
} & Pick<AriaAttributes, "aria-invalid" | "aria-describedby">>(function NodeRequirementsSelect({ value, onChange, id, ariaLabel, ...aria }, ref) {
  const { t } = useTranslation("settings");
  const [pending, setPending] = useState(false);
  const [reset, setReset] = useState(0);
  const selector = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    if (reset) selector.current?.querySelector("input")?.focus();
  }, [reset]);
  const parsed = useMemo(() => parseRequirementPicks(value), [value]);
  const hasInvalid = parsed.invalid.length > 0;
  const validPicks = useMemo(() => requirementPicks(parsed.requirements), [parsed.requirements]);
  const all = useNodeLabelOptions();
  const matched = useNodeFacets(!hasInvalid && validPicks.length ? { label: validPicks } : null);
  const options = useMemo(
    () => all.options.map((option) => ({ value: option.value, label: option.label, detail: t("pull.selector.optionNodes", { count: option.nodes }) })),
    [all.options, t],
  );
  const total = all.total;
  const count = validPicks.length ? matched.data?.total : total;
  const failed = all.error || (!hasInvalid && matched.error);

  return (
    <div>
      <div className="relative" ref={selector}
        onInput={(event) => setPending(Boolean((event.target as HTMLInputElement).value))}
        onBlur={() => setPending(false)}
        onKeyDownCapture={(event) => { if (event.key === "Escape") setPending(false); }}>
        <MultiSelect
          key={reset}
          ref={ref}
          id={id}
          {...aria}
          aria-label={ariaLabel}
          allowCreate
          separators={SEPARATORS}
          value={value}
          options={options}
          className={pending && !value.length ? "pr-9" : undefined}
          placeholder={t("pull.selector.placeholder")}
          onChange={(next) => {
            setPending(false);
            // A free tag can also be the exact display name of a system label.
            onChange(next.map((pick) => options.find((item) => item.label === pick)?.value ?? pick));
          }}
        />
        {pending && !value.length && (
          <Button type="button" iconOnly size="xs" variant="ghost" className="absolute right-1 top-1/2 -translate-y-1/2"
            aria-label={t("common:picker.clear")} onMouseDown={(event) => event.preventDefault()}
            onClick={() => { setPending(false); setReset((n) => n + 1); }}>
            <ConsoleIcon.close />
          </Button>
        )}
      </div>
      {!hasInvalid && (
        <div aria-live="polite" className="mt-1 text-body text-fg-muted">
          {failed ? t("pull.selector.countUnknown")
            : count === undefined ? null
            : validPicks.length > 0 && count === 0 ? <Notice tone="warning" title={t("pull.selector.noMatch")} />
            : validPicks.length === 0 ? t("pull.selector.allNodes", { count }) : t("pull.selector.matches", { count, total })}
        </div>
      )}
      <p className="mt-1 text-label text-fg-muted">{t("pull.selector.semantics")} <HelpTip content={t("pull.selector.semanticsHelp")} /></p>
    </div>
  );
});

export default NodeRequirementsSelect;
