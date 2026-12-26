import { useMemo, useState, type ReactNode } from "react";
import { Badge, type BadgeStatus } from "../../components/ui/badge";
import { Button } from "../../components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "../../components/ui/dialog";
import ResourceTable from "../../components/resourceTable/ResourceTable";
import { Facts, type Fact } from "../../ui-kit/Facts";
import { Tabs, TabsList, TabItem, TabPanel } from "../../ui-kit/Tabs";
import NetworkPairMatrix, { PairCell, pairBandwidth } from "./NetworkPairMatrix";
import { useTranslation } from "react-i18next";
import type { NetworkDetail, NetworkTestPair, NetworkTestRail, NetworkTestRun, NetworkTestStatus } from "../../networkTypes";
import NetworkTestOverview from "./NetworkTestOverview";
import { RemoveHCAButton } from "./RDMAEndpoints";
import { usesRails } from "./networkDisplay";
import EvidenceTable, { PAIR_DIALOG_STYLE, PortAddress } from "./EvidenceTable";
import CardTestResult from "./CardTestResult";
import { isCardKind } from "./cardTest";
import { failureText as failureTextOf } from "./testFailure";

type T = (key: string, options?: Record<string, unknown>) => string;

const statusTone: Record<NetworkTestStatus, BadgeStatus> = { passed: "success", partial: "warning", failed: "danger" };

/** Codes the client knows how to say; anything else shows the server's text. */
const knownCodes = new Set([
  "offline", "deleted", "no_address", "no_hca", "tool_missing", "no_roce_v2_gid", "tool_failed",
  "no_peer_rail", "listener_failed", "rpc_failed", "probe_failed", "bandwidth_failed",
]);

/** A failure in the viewer's language: the code with the node it is about and the tool's own detail. */
export function failureText(t: T, f: { code?: string; side?: string; error?: string }, node?: string) {
  return failureTextOf(t, "test.error", knownCodes, f, node);
}

/** Which node a failed rail is about, and the rail's name on that node. */
function railAtFault(pair: NetworkTestPair, rail: NetworkTestRail) {
  if (rail.side === "target" || !rail.rail) return { uuid: pair.target_uuid, name: pair.target_name, hca: rail.target_rail ?? "" };
  return { uuid: pair.source_uuid, name: pair.source_name, hca: rail.rail };
}

interface Problem {
  key: string;
  node: string;
  nodeUUID: string;
  hca?: string;
  text: string;
  pairs: NetworkTestPair[];
}

/**
 * Failures grouped by what caused them: a rail on one node, or a whole node
 * (offline, no tool, no address). This is what to fix first.
 */
function problems(t: T, run: NetworkTestRun): Problem[] {
  const out = new Map<string, Problem>();
  const add = (p: Omit<Problem, "pairs">, pair: NetworkTestPair) => {
    const seen = out.get(p.key);
    if (!seen) out.set(p.key, { ...p, pairs: [pair] });
    else if (seen.pairs[seen.pairs.length - 1] !== pair) seen.pairs.push(pair);
  };
  for (const pair of run.pairs) {
    if (pair.status === "passed") continue;
    if (pair.code || !pair.rails?.length) {
      const onTarget = pair.side === "target";
      const node = onTarget ? pair.target_name : pair.side === "source" ? pair.source_name : `${pair.source_name} → ${pair.target_name}`;
      const uuid = onTarget ? pair.target_uuid : pair.source_uuid;
      const endpoint = pair.side ? uuid : `${pair.source_uuid}>${pair.target_uuid}`;
      add({ key: `pair|${pair.code ?? pair.error}|${endpoint}`, node, nodeUUID: uuid, text: failureText(t, pair, node) || t("test.failed") }, pair);
      continue;
    }
    for (const rail of pair.rails ?? []) {
      if (rail.passed) continue;
      const at = railAtFault(pair, rail);
      add({ key: `rail|${at.uuid}|${at.hca}|${rail.code ?? rail.error}`, node: at.name, nodeUUID: at.uuid, hca: at.hca, text: failureText(t, rail, at.name) || t("test.failed") }, pair);
    }
  }
  return [...out.values()];
}

/** The latest run of a network: what failed, then the pairs. */
export default function NetworkTestResult({ network, run, onChanged }: {
  network: NetworkDetail;
  run: NetworkTestRun | null;
  onChanged: (detail: NetworkDetail) => void;
}) {
  const { t } = useTranslation("networks");
  if (!run) return <section className="grid gap-2">
    <h3 className="text-body font-semibold">{t("test.overview.title")}</h3>
    <p className="text-body text-fg-muted">{t("test.none")}</p>
  </section>;
  return <section className="min-w-0 space-y-4">
    <NetworkTestOverview run={run} />
    {run.status === "done" && (isCardKind(run.kind)
      ? <CardTestResult run={run} />
      : <PairResults key={run.id} network={network} run={run} onChanged={onChanged} />)}
  </section>;
}

function PairResults({ network, run, onChanged }: { network: NetworkDetail; run: NetworkTestRun; onChanged: (detail: NetworkDetail) => void }) {
  const { t } = useTranslation("networks");
  const [pair, setPair] = useState<NetworkTestPair | null>(null);
  const [open, setOpen] = useState(false);
  const openPair = (selected: NetworkTestPair) => { setPair(selected); setOpen(true); };
  const found = useMemo(() => problems(t, run), [t, run]);
  const renderPair = (p: NetworkTestPair) => <PairCell t={t} pair={p} run={run} onOpen={openPair} failure={failureText(t, p)} />;

  return (
    <div className="min-w-0 space-y-4">
      {run.kind === "rdma_tool" && <p className="text-label text-fg-muted">{t("test.matrixMean")}</p>}
      <Tabs key={run.id} defaultValue="pairs" variant="underline">
        <TabsList aria-label={t("test.result")} className="mx-0 max-w-full px-0">
          <TabItem value="pairs" label={t(run.pattern === "ring" ? "test.nodePairs" : "test.globalMatrix")} />
          <TabItem value="issues" label={t("test.problems")} badge={found.length} />
        </TabsList>
        <TabPanel value="pairs" keepMounted className="pt-3">
          {run.pattern === "ring"
            ? <PairList pairs={run.pairs} renderPair={renderPair} />
            : <NetworkPairMatrix run={run} renderPair={renderPair} />}
        </TabPanel>
        <TabPanel value="issues" className="min-h-[240px] pt-3">
          {found.length === 0 ? <p className="text-fg-muted">{t("test.noProblems")}</p> : (
            <ResourceTable<Problem>
              embedded
              tableId="network-test-problems"
              rowKey="key"
              data={found}
              expandable={{ expandedRowRender: problem => <PairList pairs={problem.pairs} renderPair={renderPair} /> }}
              columns={[
                { key: "where", title: t("test.problemWhere"), width: 170, lines: 3, render: (_, p) => <span>{p.node}{p.hca && <code className="ml-1.5 font-mono">{p.hca}</code>}</span> },
                { key: "pairs", title: t("test.problemPairs"), width: 100, render: (_, p) => t("test.pairsAffected", { count: p.pairs.length }) },
                // The whole reason: a tool's own message may run to several lines.
                { key: "why", title: t("test.problemWhy"), width: 260, lines: 8, render: (_, p) => <span title={p.text}>{p.text}</span> },
                {
                  key: "actions",
                  role: "actions",
                  title: t("table.actions"),
                  width: 100,
                  render: (_, p) => (p.hca && usesRails(network.type)
                    ? <RemoveHCAButton network={network} hca={p.hca} nodeUUID={p.nodeUUID} nodeName={p.node} onChanged={onChanged} label={t("rail.removeShort")} />
                    : null),
                },
              ]}
            />
          )}
        </TabPanel>
      </Tabs>
      <PairDetail network={network} run={run} pair={pair} open={open} onClose={() => setOpen(false)}
        onChanged={(d) => { setOpen(false); onChanged(d); }} />
    </div>
  );
}

function PairList({ pairs, renderPair }: { pairs: NetworkTestPair[]; renderPair: (pair: NetworkTestPair) => ReactNode }) {
  const { t } = useTranslation("networks");
  return (
    <ResourceTable<NetworkTestPair>
      embedded
      tableId="network-test-pairs"
      rowKey={(p) => `${p.source_uuid}>${p.target_uuid}`}
      data={pairs}
      columns={[
        { key: "source", title: t("test.source"), width: 200, render: (_, p) => <span title={p.source_name}>{p.source_name}</span> },
        { key: "target", title: t("test.target"), width: 200, render: (_, p) => <span title={p.target_name}>{p.target_name}</span> },
        { key: "result", title: t("test.result"), width: 220, render: (_, p) => renderPair(p) },
      ]}
    />
  );
}

/** One pair: its endpoints, and rail by rail for RDMA, with a way to drop a failing rail. */
function PairDetail({ network, run, pair, open, onClose, onChanged }: {
  network: NetworkDetail;
  run: NetworkTestRun;
  pair: NetworkTestPair | null;
  open: boolean;
  onClose: () => void;
  onChanged: (detail: NetworkDetail) => void;
}) {
  const { t } = useTranslation("networks");
  if (!pair) return null;
  const rails = pair.rails ?? [];
  const gbps = pairBandwidth(run, pair);
  const pairFailure = failureText(t, pair);
  const facts: Fact[] = [{ key: "result", label: t("test.result"), value: <Badge size="sm" status={statusTone[pair.status]}>{t(`test.status.${pair.status}`)}</Badge> }];
  if (pair.target) facts.push({ key: "target", label: t("test.targetAddress"), value: <code className="font-mono">{pair.target}</code> });
  if (pair.reachable && pair.rtt_ms_p50 > 0) facts.push({ key: "rtt", label: "RTT", value: t("test.rtt", { p50: pair.rtt_ms_p50.toFixed(2), p99: pair.rtt_ms_p99.toFixed(2) }) });
  if (run.bandwidth && gbps != null && gbps > 0) facts.push({ key: "bandwidth", label: t(run.kind === "rdma_tool" ? "test.meanBandwidth" : "test.bandwidth"), value: t("test.gbps", { value: gbps.toFixed(1) }) });
  if (pairFailure) facts.push({ key: "why", label: t("test.problemWhy"), value: pairFailure });
  return (
    <Dialog open={open} onOpenChange={(next) => { if (!next) onClose(); }}>
      <DialogContent nestedBackdrop className="flex flex-col" style={PAIR_DIALOG_STYLE} closeButtonLabel={t("actions.close")}>
        <DialogHeader><DialogTitle>{`${pair.source_name} → ${pair.target_name}`}</DialogTitle></DialogHeader>
        <div className="min-h-0 overflow-y-auto">
          <Facts framed={false} className="mb-3" items={facts} />
          {rails.length > 0 && (
            <EvidenceTable<NetworkTestRail>
              rowKey={(r) => `${r.rail}>${r.target_rail ?? ""}`}
              rows={rails}
              columns={[
                { key: "source", title: t("test.sourceHCA"), render: (r) => <PortAddress name={r.rail} ip={r.source_ip} /> },
                { key: "target", title: t("test.targetHCA"), render: (r) => <PortAddress name={r.target_rail} ip={r.target_ip} /> },
                {
                  key: "result", title: t("test.result"), wrap: true,
                  render: (r) => (r.passed
                    ? <Badge size="sm" status="success">{t("test.gbps", { value: r.gbps.toFixed(1) })}</Badge>
                    : <span className="inline-flex flex-wrap items-center gap-1.5"><Badge size="sm" status="danger">{t("test.failed")}</Badge><span>{failureText(t, r, railAtFault(pair, r).name)}</span></span>),
                },
                {
                  key: "actions", title: t("table.actions"),
                  render: (r) => {
                    if (r.passed || !usesRails(network.type)) return null;
                    const at = railAtFault(pair, r);
                    return at.hca ? <RemoveHCAButton network={network} hca={at.hca} nodeUUID={at.uuid} nodeName={at.name} onChanged={onChanged} label={t("rail.removeShort")} /> : null;
                  },
                },
              ]}
            />
          )}
          {rails.length > 0 && <p className="mt-3 text-body text-fg-muted">{t("test.retestHint")}</p>}
        </div>
        <DialogFooter><Button variant="secondary" onClick={onClose}>{t("actions.close")}</Button></DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
