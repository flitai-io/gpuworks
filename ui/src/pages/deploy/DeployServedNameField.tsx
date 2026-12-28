import { useRef } from "react";
import { InputGroup, InputGroupAddon, InputGroupButton, InputGroupInput } from "../../components/ui/input-group";
import { ConsoleIcon } from "../../ui-kit/consoleIcons";
import { useDeployFormInstance, useDeployWatch, DeployField } from "../../ui-kit/form/DeployForm";
import { useTranslation } from "react-i18next";
import type { Model } from "../../api";

export default function DeployServedNameField({
  model,
  hideLabel = false,
}: {
  model?: Model;
  hideLabel?: boolean;
}) {
  const { t } = useTranslation("deploy");
  const input = useRef<HTMLInputElement>(null);
  const form = useDeployFormInstance();
  const value = useDeployWatch("served_name", { form, preserve: true });
  const fallback = model?.name || model?.source_id;
  return (
    <DeployField
      label={hideLabel ? undefined : t("basic.servedName")}
      name="served_name"
      extra={
        !String(value || "").trim() && fallback
          ? t("basic.servedNameFallback", { name: fallback })
          : undefined
      }
    >
      {({ onChange, ...field }) => (
        <InputGroup>
          <InputGroupInput {...field} ref={input} type="text" placeholder={fallback || "qwen3-8b"}
            aria-label={t("basic.servedName")} onChange={event => onChange(event.target.value)} />
          {field.value && !field.disabled && (
            <InputGroupAddon align="inline-end">
              <InputGroupButton iconOnly aria-label={t("common:picker.clear")}
                onClick={() => { onChange(""); input.current?.focus(); }}>
                <ConsoleIcon.close />
              </InputGroupButton>
            </InputGroupAddon>
          )}
        </InputGroup>
      )}
    </DeployField>
  );
}
