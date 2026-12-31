import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import { Button } from "../../components/ui/button";
import type { StartOption } from "../../computeContainerApi";

function label(t: TFunction<"computeContainers">, option: StartOption): string {
  switch (option.kind) {
    case "wait": return t("startOptions.wait", { count: option.ahead ?? 0 });
    case "fewer": return t("startOptions.fewer", { count: option.count, model: option.model });
    case "other_model": return t("startOptions.other", { count: option.count, model: option.model });
    default: return t("startOptions.cpu");
  }
}

/** The ways to start that the server offers when the cards asked for are taken. */
export default function StartOptionButtons({ options, disabled, onChoose }: {
  options: StartOption[];
  disabled?: boolean;
  onChoose: (option: StartOption) => void;
}) {
  const { t } = useTranslation("computeContainers");
  return (
    <div className="flex flex-wrap gap-2">
      {options.map((option) => (
        <Button key={`${option.kind}-${option.model ?? ""}-${option.count ?? ""}`} type="button" variant="secondary" size="sm" disabled={disabled} onClick={() => onChoose(option)}>
          {label(t, option)}
        </Button>
      ))}
    </div>
  );
}
