import { useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Badge } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import { Tooltip } from "../../components/ui/tooltip";
import ResourceTable from "../../components/resourceTable/ResourceTable";
import { Facts } from "../../ui-kit/Facts";
import { Notice } from "../../ui-kit/Notice";
import EvidenceTable, { PAIR_DIALOG_STYLE, PortAddress } from "./EvidenceTable";
import type { CardShape, NetworkTestPair, NetworkTestRail, NetworkTestRun } from "../../networkTypes";
import { cardOK } from "./cardTest";
import { failureText } from "./testFailure";

type T = (key: string, options?: Record<string, unknown>) => string;

const shapeTone: Record<CardShape, "success" | "info" | "warning" | "danger"> = { full: "success", diagonal: "info", mixed: "warning", incomplete: "warning", none: "danger", untested: "danger" };

/** The shape the server read for a node pair; a run stored by an older server has none. */
function shapeOf(pair: NetworkTestPair): CardShape {
  return pair.card_shape ?? "untested";
}

const knownCodes = new Set(["offline", "deleted", "no_address", "no_hca", "unreachable", "no_card", "tool_failed", "no_peer_rail", "no_direct_link", "rpc_failed"]);

function cardFailure(t: T, f: { code?: string; side?: string; error?: string }, node?: string) {
  return failureText(t, "test.card.error", knownCodes, f, node);
}

function pairNode(pair: NetworkTestPair, side?: string) {
  return side === "target" ? pair.target_name : side === "source" ? pair.source_name : undefined;
}

/**
 * The latest card test of an accelerator network. It answers one question
 * first, in words: which cards can be used together. The node pairs and each
 * pair's cards are the evidence below it.
 */
export default function CardTestResult({ run }: { run: NetworkTestRun }) {
  const { t } = useTranslation("networks");
  const [pair, setPair] = useState<NetworkTestPair | null>(null);
  const [open, setOpen] = useState(false);
  const openPair = (selected: NetworkTestPair) => { setPair(selected); setOpen(true); };
  // The verdict is the server's reading of this run; what is left here is to
  // name the node pairs that differ from it.
  const verdict = run.card_shape;
  const oddPairs = useMemo(() => (verdict ? run.pairs.filter((p) => shapeOf(p) !== verdict) : []), [run, verdict]);
  const matrix = run.kind === "card_matrix";
  const odd = oddPairs.map((p) => `${p.source_name} ↔ ${p.target_name}`);
  const shown = odd.slice(0, 5).join(t("test.card.listSeparator"));
  return (
    <div className="min-w-0">
      {verdict && (
        <Notice className="mb-4" tone={odd.length > 0 && shapeTone[verdict] === "success" ? "warning" : shapeTone[verdict]}
          title={t(`test.card.verdict.${matrix ? "matrix" : "ping"}.${verdict}`)}>
          {odd.length > 0 && <span className="text-body text-fg-default">{t("test.card.odd", { count: odd.length, pairs: shown + (odd.length > 5 ? t("test.card.more", { count: odd.length - 5 }) : "") })}</span>}
        </Notice>
      )}
      {run.pairs.length === 1
        ? <CardPairView run={run} pair={run.pairs[0]} />
        : run.pattern === "ring"
          ? <ShapeList run={run} onOpen={openPair} />
          : <ShapeOverview run={run} onOpen={openPair} />}
      {run.pairs.length > 1 && <ShapeLegend matrix={matrix} incomplete={run.pairs.some((p) => p.card_shape === "incomplete")} />}
      <p className="mt-2 text-label text-fg-muted">{t("test.card.measuredAt")}</p>
      {pair && (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent nestedBackdrop className="flex flex-col" style={PAIR_DIALOG_STYLE} closeButtonLabel={t("actions.close")}>
            <DialogHeader><DialogTitle>{`${pair.source_name} ↔ ${pair.target_name}`}</DialogTitle></DialogHeader>
            <div className="min-h-0 overflow-y-auto"><CardPairView run={run} pair={pair} /></div>
            <DialogFooter><Button variant="secondary" onClick={() => setOpen(false)}>{t("actions.close")}</Button></DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function shapeLabel(t: T, matrix: boolean, pair: NetworkTestPair) {
  const shape = shapeOf(pair);
  const label = t(`test.card.shape.${matrix ? "matrix" : "ping"}.${shape}`);
  return shape === "mixed" || shape === "incomplete" ? `${label} ${pair.rail_passed_count ?? 0}/${pair.rail_count ?? 0}` : label;
}

function ShapeTag({ run, pair, onOpen }: { run: NetworkTestRun; pair: NetworkTestPair; onOpen: () => void }) {
  const { t } = useTranslation("networks");
  const label = shapeLabel(t, run.kind === "card_matrix", pair);
  const why = cardFailure(t, pair, pairNode(pair, pair.side));
  const tag = (
    <button type="button" onClick={onOpen} aria-label={`${pair.source_name} ↔ ${pair.target_name}: ${label}`}
      className="inline-flex cursor-pointer rounded-sm outline-none hover:brightness-95 focus-visible:ring-2 focus-visible:ring-focus-ring">
      <Badge size="sm" status={shapeTone[shapeOf(pair)]}>{label}</Badge>
    </button>
  );
  return why ? <Tooltip content={why}>{tag}</Tooltip> : tag;
}

function ShapeLegend({ matrix, incomplete }: { matrix: boolean; incomplete: boolean }) {
  const { t } = useTranslation("networks");
  const shapes: CardShape[] = matrix ? ["full", "diagonal", "mixed", "none"] : ["full", "mixed", "none"];
  if (incomplete) shapes.push("incomplete");
  return (
    <div className="mt-3 flex flex-wrap items-center gap-1.5">
      {shapes.map((shape) => <Badge size="sm" key={shape} status={shapeTone[shape]}>{t(`test.card.shape.${matrix ? "matrix" : "ping"}.${shape}`)}</Badge>)}
      <span className="text-body text-fg-muted">{t("test.card.openHint")}</span>
    </div>
  );
}

/** Every node pair of a mesh, one cell each; a pair is probed once, so the cell is the same on both sides of the diagonal. */
function ShapeOverview({ run, onOpen }: { run: NetworkTestRun; onOpen: (p: NetworkTestPair) => void }) {
  const { t } = useTranslation("networks");
  const nodes = useMemo(() => {
    const seen = new Map<string, string>();
    for (const p of run.pairs) {
      seen.set(p.source_uuid, p.source_name);
      seen.set(p.target_uuid, p.target_name);
    }
    return [...seen.entries()].map(([uuid, name]) => ({ uuid, name })).sort((a, b) => a.name.localeCompare(b.name));
  }, [run]);
  const byKey = new Map<string, NetworkTestPair>();
  for (const p of run.pairs) {
    byKey.set(`${p.source_uuid}>${p.target_uuid}`, p);
    byKey.set(`${p.target_uuid}>${p.source_uuid}`, p);
  }
  return <EvidenceTable pinFirst rows={nodes} rowKey={(node) => node.uuid} columns={[
    { key: "node", title: t("test.card.overview"), render: (node) => node.name },
    ...nodes.map((other) => ({
      key: other.uuid,
      title: other.name,
      render: (node: { uuid: string }) => {
        if (node.uuid === other.uuid) return <span className="text-fg-muted">—</span>;
        const pair = byKey.get(`${node.uuid}>${other.uuid}`);
        return pair ? <ShapeTag run={run} pair={pair} onOpen={() => onOpen(pair)} /> : null;
      },
    })),
  ]} />;
}

function ShapeList({ run, onOpen }: { run: NetworkTestRun; onOpen: (p: NetworkTestPair) => void }) {
  const { t } = useTranslation("networks");
  return (
    <ResourceTable<NetworkTestPair>
      embedded
      tableId="network-test-card-pairs"
      rowKey={(p) => `${p.source_uuid}>${p.target_uuid}`}
      data={run.pairs}
      columns={[
        { key: "source", title: t("test.source"), width: 200, render: (_, p) => <span title={p.source_name}>{p.source_name}</span> },
        { key: "target", title: t("test.target"), width: 200, render: (_, p) => <span title={p.target_name}>{p.target_name}</span> },
        { key: "result", title: t("test.result"), width: 220, render: (_, p) => <ShapeTag run={run} pair={p} onOpen={() => onOpen(p)} /> },
      ]}
    />
  );
}

/** One node pair: a grid of its cards for a matrix, a list for same-named cards. */
function CardPairView({ run, pair }: { run: NetworkTestRun; pair: NetworkTestPair }) {
  const { t } = useTranslation("networks");
  const rails = pair.rails ?? [];
  const why = cardFailure(t, pair, pairNode(pair, pair.side));
  return (
    <>
      <Facts framed={false} className="mb-3" items={[
        { key: "result", label: t("test.result"), value: <Badge size="sm" status={shapeTone[shapeOf(pair)]}>{shapeLabel(t, run.kind === "card_matrix", pair)}</Badge> },
        ...(why ? [{ key: "why", label: t("test.problemWhy"), value: why }] : []),
      ]} />
      {rails.length > 0 && (run.kind === "card_matrix" ? <CardGrid pair={pair} /> : <CardList pair={pair} />)}
    </>
  );
}

function CardCell({ pair, rail }: { pair: NetworkTestPair; rail?: NetworkTestRail }) {
  const { t } = useTranslation("networks");
  if (!rail) return <span className="text-fg-muted">—</span>;
  const skipped = rail.code === "no_direct_link";
  const ok = cardOK(rail);
  const text = ok ? t("test.card.rtt", { value: (rail.rtt_ms ?? 0).toFixed(2) }) : cardFailure(t, rail, pairNode(pair, rail.side));
  const outcome = skipped ? t("test.card.shape.matrix.untested") : ok ? t("test.reachable") : t("test.card.unreachable");
  const label = `${rail.rail} → ${rail.target_rail}: ${outcome}`;
  return (
    <Tooltip content={rail.source_ip || rail.target_ip ? `${rail.source_ip ?? ""} → ${rail.target_ip ?? ""} · ${text}` : text}>
      <Badge size="sm" role="img" tabIndex={0} status={ok ? "success" : "neutral"} aria-label={label}>{skipped ? outcome : ok ? "✓" : "✗"}</Badge>
    </Tooltip>
  );
}

function CardGrid({ pair }: { pair: NetworkTestPair }) {
  const probed = (pair.rails ?? []).filter((r) => r.rail && r.target_rail);
  const sources = [...new Set(probed.map((r) => r.rail))];
  const targets = [...new Set(probed.map((r) => r.target_rail as string))];
  const byKey = new Map(probed.map((r) => [`${r.rail}>${r.target_rail}`, r]));
  return <EvidenceTable pinFirst rows={sources} rowKey={(card) => card} columns={[
    { key: "card", title: `${pair.source_name} \\ ${pair.target_name}`, render: (card) => <code className="font-mono">{card}</code> },
    ...targets.map((target) => ({
      key: `to:${target}`,
      title: <code className="font-mono">{target}</code>,
      render: (card: string) => <CardCell pair={pair} rail={byKey.get(`${card}>${target}`)} />,
    })),
  ]} />;
}

function CardList({ pair }: { pair: NetworkTestPair }) {
  const { t } = useTranslation("networks");
  return (
    <EvidenceTable<NetworkTestRail>
      rowKey={(r) => `${r.rail}>${r.target_rail ?? ""}`}
      rows={pair.rails ?? []}
      columns={[
        { key: "source", title: pair.source_name, render: (r) => <PortAddress name={r.rail} ip={r.source_ip} /> },
        { key: "target", title: pair.target_name, render: (r) => <PortAddress name={r.target_rail} ip={r.target_ip} /> },
        {
          key: "result", title: t("test.result"), wrap: true,
          render: (r) => {
            if (cardOK(r)) return <Badge size="sm" status="success">{t("test.card.rtt", { value: (r.rtt_ms ?? 0).toFixed(2) })}</Badge>;
            const skipped = r.code === "no_direct_link";
            return (
              <span className="inline-flex flex-wrap items-center gap-1.5">
                <Badge size="sm" status={skipped ? "neutral" : "danger"}>{skipped ? t("test.card.shape.ping.untested") : t("test.card.unreachable")}</Badge>
                <span>{cardFailure(t, r, pairNode(pair, r.side))}</span>
              </span>
            );
          },
        },
      ]}
    />
  );
}
