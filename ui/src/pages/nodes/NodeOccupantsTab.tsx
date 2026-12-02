import { useTranslation } from "react-i18next";
import { Link } from "react-router-dom";
import { usePolling } from "../../api";
import EmptyState from "../../components/EmptyState";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../components/ui/table";
import { formatTime } from "../../i18n/datetime";
import { nodeOccupantsApi, type Occupant } from "../../nodeOccupantsApi";
import { localizedLabel } from "../../tasksApi";
import { Notice } from "../../ui-kit/Notice";
import { Spinner } from "../../ui-kit/Spinner";

const REFRESH_MS = 10000;

/** The colour of an occupant's state word: running is good, a failure is not, anything else is on its way or at rest. */
function stateStatus(state: string): BadgeStatus {
  if (state === "running" || state === "ready") return "success";
  if (state === "failed" || state === "error") return "danger";
  if (state === "starting" || state === "pending" || state === "stopping") return "info";
  return "neutral";
}

const dash = <span className="text-fg-muted">—</span>;

function OccupantRow({ occupant }: { occupant: Occupant }) {
  const { t, i18n } = useTranslation("nodes");
  const state = localizedLabel(occupant.state_label, i18n.language) || occupant.state;
  return (
    <TableRow>
      <TableCell><Link to={occupant.link}>{occupant.name}</Link></TableCell>
      <TableCell>{t(`occupants.kind.${occupant.kind}`, { defaultValue: occupant.kind })}</TableCell>
      <TableCell>{occupant.parent?.name ?? dash}</TableCell>
      <TableCell>{occupant.cards.length ? occupant.cards.map((index) => `#${index}`).join(", ") : dash}</TableCell>
      <TableCell>{occupant.ports.length ? occupant.ports.join(", ") : dash}</TableCell>
      <TableCell><Badge status={stateStatus(occupant.state)}>{state}</Badge></TableCell>
      <TableCell>{occupant.started_at ? formatTime(occupant.started_at) : dash}</TableCell>
    </TableRow>
  );
}

/**
 * NodeOccupantsTab is what runs on a node now: inference instances, and for
 * an administrator app instances and job runs, with the cards and ports each
 * holds. The server decides what the caller may see; the list refreshes
 * every few seconds while the tab is open.
 */
export default function NodeOccupantsTab({ nodeUUID }: { nodeUUID: string }) {
  const { t } = useTranslation("nodes");
  const occupants = usePolling(() => nodeOccupantsApi.occupants(nodeUUID), REFRESH_MS, [nodeUUID]);
  const data = occupants.data;
  if (!data && occupants.error) {
    return <Notice tone="danger" role="alert" title={t("occupants.loadFailed")} action={<Button variant="secondary" onClick={() => void occupants.refetch()}>{t("occupants.retry")}</Button>}>{occupants.error.message}</Notice>;
  }
  if (!data) return <Spinner label={t("occupants.loading")} />;
  return (
    <div className="flex flex-col gap-3">
      {data.unavailable.length > 0 && <Notice tone="warning" title={t("occupants.unavailable")} action={<Button variant="secondary" onClick={() => void occupants.refetch()}>{t("occupants.retry")}</Button>} />}
      {data.items.length === 0 ? <EmptyState compact description={t("occupants.empty")} /> : (
        <Table size="md">
          <TableHeader>
            <TableRow>
              {(["name", "kind", "parent", "cards", "ports", "state", "startedAt"] as const).map((column) => <TableHead key={column}>{t(`occupants.columns.${column}`)}</TableHead>)}
            </TableRow>
          </TableHeader>
          <TableBody>{data.items.map((occupant) => <OccupantRow key={`${occupant.kind}/${occupant.id}`} occupant={occupant} />)}</TableBody>
        </Table>
      )}
    </div>
  );
}
