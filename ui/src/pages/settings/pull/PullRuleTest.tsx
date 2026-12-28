import { useId, useRef, useState, type ReactElement } from "react";
import { useTranslation } from "react-i18next";
import { api, type Node, type SourceProbeOutcome } from "../../../api";
import { APIError } from "../../../apiError";
import { nodeDisplayName } from "../../../nodeDisplay";
import NodePicker from "../../../nodes/NodePicker";
import { Badge } from "../../../components/ui/badge";
import { Button } from "../../../components/ui/button";
import { Field, FieldDescription, FieldLabel } from "../../../components/ui/field";
import { Input } from "../../../components/ui/input";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "../../../components/ui/table";
import { Tooltip } from "../../../components/ui/tooltip";
import { FramedTable } from "../../../ui-kit/FramedTable";
import { Notice } from "../../../ui-kit/Notice";
import { pullErrorText } from "./pullFormat";

/** The repository asked about when the operator does not name one (the server's own default). */
export const DEFAULT_TEST_REPO = "Qwen/Qwen3-0.6B";
/** How many nodes one test may ask. */
export const MAX_TEST_NODES = 5;

interface Row {
  key: string;
  node: string;
  pending?: boolean;
  nodeError?: string;
  outcome?: SourceProbeOutcome;
}

/** One node's answer: still running, the addresses it tried, or why it could not be asked. */
interface NodeAnswer {
  uuid: string;
  name: string;
  pending: boolean;
  outcomes: SourceProbeOutcome[];
  error?: string;
}

function rowsOf(answers: NodeAnswer[]): Row[] {
  return answers.flatMap((answer): Row[] => {
    if (answer.pending || answer.error !== undefined || answer.outcomes.length === 0) {
      return [{ key: answer.uuid, node: answer.name, pending: answer.pending, nodeError: answer.error ?? "" }];
    }
    return answer.outcomes.map((outcome, index) => ({ key: `${answer.uuid}:${index}`, node: answer.name, outcome }));
  });
}

/** An outcome whose reason is read on hover or by keyboard. */
function Explained({ reason, children }: { reason?: string; children: ReactElement }) {
  if (!reason) return children;
  return <Tooltip content={<div className="max-w-80 [overflow-wrap:anywhere]">{reason}</div>}><span tabIndex={0} className="inline-flex rounded-sm">{children}</span></Tooltip>;
}

function StatusCell({ outcome }: { outcome: SourceProbeOutcome }) {
  const { t } = useTranslation("settings");
  switch (outcome.status) {
    case "ok":
      return <Badge size="sm" status="success">{t("pull.rules.test.ok")}</Badge>;
    case "auth_required":
      return <Explained reason={t("pull.rules.test.authHelp", { code: outcome.code ?? "" })}><Badge size="sm" status="warning">{t("pull.rules.test.authRequired")}</Badge></Explained>;
    case "http_error":
      return <Badge size="sm" status="danger">{t("pull.rules.test.httpError", { code: outcome.code ?? "" })}</Badge>;
    default:
      return <Explained reason={outcome.error}><Badge size="sm" status="danger">{t("pull.rules.test.unreachable")}</Badge></Explained>;
  }
}

/**
 * PullRuleTest asks 1 to 5 online nodes whether they reach the addresses of
 * the site rule being edited (the unsaved draft, POST /pull/source-rules/test,
 * one request per node, all at once) and lists, per node and address, what
 * each answered as it arrives: usable, wanting a login (401/403, a credential
 * problem and not a wrong address), another HTTP status, or unreachable.
 * Nothing is saved.
 */
export default function PullRuleTest({
  match,
  endpoints,
  allowUpstream,
}: {
  match: string;
  endpoints: string[];
  allowUpstream: boolean;
}) {
  const { t } = useTranslation("settings");
  const { t: tCommon } = useTranslation("common");
  const id = useId();
  const [nodes, setNodes] = useState<Node[]>([]);
  const [repo, setRepo] = useState(DEFAULT_TEST_REPO);
  const [answers, setAnswers] = useState<NodeAnswer[] | null>(null);
  const [error, setError] = useState("");
  // A newer run replaces the answers of one still in flight.
  const runID = useRef(0);

  const run = async () => {
    const runId = ++runID.current;
    const asked = nodes.map((node): NodeAnswer => ({ uuid: node.uuid, name: nodeDisplayName(node) || node.uuid, pending: true, outcomes: [] }));
    setError("");
    setAnswers(asked);
    const settle = (uuid: string, update: Partial<NodeAnswer>) => {
      if (runID.current !== runId) return;
      setAnswers((current) => current?.map((answer) => (answer.uuid === uuid ? { ...answer, ...update, pending: false } : answer)) ?? null);
    };
    const body = {
      match: match.trim(),
      endpoints: endpoints.map((item) => item.trim()).filter(Boolean),
      allow_upstream: allowUpstream,
      repo: repo.trim() || undefined,
    };
    await Promise.all(
      asked.map(async (answer) => {
        try {
          const result = await api.testPullSourceRule({ ...body, node_uuid: answer.uuid });
          settle(answer.uuid, { name: result.node_name || answer.name, outcomes: result.outcomes });
        } catch (err) {
          // A rejected draft is the rule's problem, not the node's: say it once.
          if (err instanceof APIError && err.status === 400) {
            if (runID.current === runId) {
              setAnswers(null);
              setError(pullErrorText(t, tCommon, err));
            }
            return;
          }
          settle(answer.uuid, { error: pullErrorText(t, tCommon, err) });
        }
      }),
    );
  };

  const running = answers?.some((answer) => answer.pending) ?? false;
  const rows = answers ? rowsOf(answers) : [];
  return (
    <section aria-label={t("pull.rules.test.title")} className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <h3 className="text-body font-semibold text-fg-default">{t("pull.rules.test.title")}</h3>
        <p className="text-body text-fg-muted">{t("pull.rules.test.help")}</p>
      </div>
      <Field>
        <FieldLabel className="w-fit max-w-full" htmlFor={`${id}-nodes`}>{t("pull.rules.test.nodes")}</FieldLabel>
        <NodePicker
          id={`${id}-nodes`}
          mode="multiple"
          value={nodes.map((node) => node.uuid)}
          onChange={(_, picked) => setNodes(picked)}
          filter={{ state: ["online"] }}
          maxCount={MAX_TEST_NODES}
          placeholder={t("pull.rules.test.nodesPlaceholder")}
          notFoundContent={t("pull.rules.test.noOnlineNodes")}
          aria-label={t("pull.rules.test.nodes")}
          aria-describedby={`${id}-nodes-help`}
          style={{ width: "100%" }}
        />
        <FieldDescription id={`${id}-nodes-help`}>{t("pull.rules.test.nodesHelp", { max: MAX_TEST_NODES })}</FieldDescription>
      </Field>
      <Field>
        <FieldLabel className="w-fit max-w-full" htmlFor={`${id}-repo`}>{t("pull.rules.test.repo")}</FieldLabel>
        <Input id={`${id}-repo`} autoComplete="off" value={repo} aria-describedby={`${id}-repo-help`} onChange={(event) => setRepo(event.target.value)} />
        <FieldDescription id={`${id}-repo-help`}>{t("pull.rules.test.repoHelp")}</FieldDescription>
      </Field>
      <Button variant="tertiary" className="self-start" loading={running} disabled={nodes.length === 0 || !match.trim()} onClick={() => void run()}>
        {t("pull.rules.test.run")}
      </Button>
      {error && <Notice tone="danger" title={error} />}
      {answers && (
        <FramedTable aria-label={t("pull.rules.test.resultLabel")}>
          <TableHeader>
            <TableRow>
              <TableHead>{t("pull.rules.test.node")}</TableHead>
              <TableHead>{t("pull.rules.test.address")}</TableHead>
              <TableHead>{t("pull.rules.test.result")}</TableHead>
              <TableHead>{t("pull.rules.test.latency")}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {rows.length === 0 && <TableRow><TableCell colSpan={4} className="text-fg-muted">{t("pull.rules.test.empty")}</TableCell></TableRow>}
            {rows.map((row) => (
              <TableRow key={row.key}>
                <TableCell className="[overflow-wrap:anywhere]">{row.node}</TableCell>
                <TableCell className="[overflow-wrap:anywhere]">
                  {row.outcome ? row.outcome.base
                    : row.pending ? <span className="text-fg-muted">{t("pull.rules.test.pending")}</span>
                    : <span className="text-fg-danger">{row.nodeError || t("pull.rules.test.noAnswer")}</span>}
                </TableCell>
                <TableCell className="whitespace-nowrap">{row.outcome && <StatusCell outcome={row.outcome} />}</TableCell>
                <TableCell className="whitespace-nowrap">{row.outcome && row.outcome.latency_ms > 0 ? t("pull.rules.test.ms", { ms: row.outcome.latency_ms }) : ""}</TableCell>
              </TableRow>
            ))}
          </TableBody>
        </FramedTable>
      )}
    </section>
  );
}
