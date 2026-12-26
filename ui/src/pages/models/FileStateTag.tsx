import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Tooltip } from "../../components/ui/tooltip";
import { presenceVisual } from "./modelPresenceDisplay";

const STATUS: Record<string, "danger" | "warning" | "success" | "info"> = { red: "danger", orange: "warning", green: "success", blue: "info", processing: "info" };

/** A model file's state; its whole text is in the tooltip, for a column too narrow to show it. */
export function FileStateTag({ state }: { state: string }) {
  const { t } = useTranslation("models");
  const visual = presenceVisual[state];
  const label = visual ? t(visual.labelKey) : state;
  return <Tooltip content={label}>
    <Badge size="sm" status={(visual && STATUS[visual.color]) ?? "neutral"} className="model-file-state-tag" tabIndex={0}><span className="truncate">{label}</span></Badge>
  </Tooltip>;
}
