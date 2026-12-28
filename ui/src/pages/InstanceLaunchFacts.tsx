import { Accordion, AccordionItem, AccordionTrigger, AccordionContent } from "../components/ui/accordion";
import EmptyState from "../components/EmptyState";
import { Facts } from "../ui-kit/Facts";
import { Spinner } from "../ui-kit/Spinner";
import { useCallback, useEffect, useRef, useState } from "react";
import { Button } from "../components/ui/button";
import { Alert } from "../pages/DeploymentControls";
import { Badge } from "../components/ui/badge";
import { useTranslation } from "react-i18next";
import {
  api,
  type InstanceLaunchFacts as LaunchFacts,
  type RuntimeContainerObservation,
  type RuntimeImageObservation,
  type RuntimeProcessObservation,
} from "../api";
import { formatTime, formatTimeSec } from "../i18n/datetime";
import { shellQuote } from "./deploy/shellQuote";
import InstanceLaunchValue from "./InstanceLaunchValue";

type LoadState = "idle" | "loading" | "ready" | "error";

function codeValue(value: unknown): React.ReactNode {
  if (value == null || value === "" || (Array.isArray(value) && value.length === 0)) return "—";
  const text = typeof value === "string" ? value : JSON.stringify(value, null, 2);
  return <InstanceLaunchValue>{text}</InstanceLaunchValue>;
}

function argvValue(values?: string[]): React.ReactNode {
  if (!values?.length) return "—";
  return codeValue(values.map(shellQuote).join(" "));
}

function statusTag(status: string, label: string): React.ReactNode {
  const color = status === "current" || status === "available" || status === "observed"
    ? "green" : status === "historical" ? "orange" : status === "unverified" ? "amber" : "gray";
  return <Badge size="sm" color={color}>{label}</Badge>;
}

function UnknownLayer({ reason }: { reason?: string }) {
  const { t } = useTranslation("deployments");
  return <EmptyState compact description={t(`instance.launchFacts.reason.${reason || "not_collected"}`, { defaultValue: t("instance.launchFacts.reason.not_collected") })} />;
}

function LayerHeading({ title, status, reason }: { title: string; status: string; reason?: string }) {
  const { t } = useTranslation("deployments");
  const label = status === "available"
    ? t("instance.launchFacts.status.available")
    : status === "observed"
      ? t("instance.launchFacts.status.observed")
      : t("instance.launchFacts.status.unknown");
  return (
    <div className="inline-flex items-center gap-2 flex-wrap">
      <span className="font-semibold">{title}</span>
      {statusTag(status, label)}
      {reason ? <span className="text-fg-muted">{t(`instance.launchFacts.reason.${reason}`, { defaultValue: t("instance.launchFacts.reason.not_collected") })}</span> : null}
    </div>
  );
}

function IntentLayer({ facts }: { facts: LaunchFacts }) {
  const { t } = useTranslation("deployments");
  const layer = facts.intent;
  if (layer.status !== "available" || !layer.value) return <UnknownLayer />;
  const value = layer.value;
  return (
    <Facts items={[
      { key: "deployment", label: t("instance.launchFacts.field.deployment"), value: value.name || `#${value.deployment_id}` },
      { key: "engine", label: t("instance.launchFacts.field.engine"), value: value.engine || "—" },
      { key: "image", label: t("instance.launchFacts.field.image"), value: codeValue(value.image) },
      { key: "servedName", label: t("instance.launchFacts.field.servedName"), value: value.served_name || "—" },
      { key: "desiredState", label: t("instance.launchFacts.field.desiredState"), value: value.desired_state },
      { key: "replicas", label: t("instance.launchFacts.field.replicas"), value: value.replicas },
      { key: "environment", label: t("instance.launchFacts.field.environment"), value: codeValue(value.env) },
      { key: "resourceLimits", label: t("instance.launchFacts.field.resourceLimits"), value: t("instance.launchFacts.resourceLimits", { vram: value.vram_limit_bytes || 0, sm: value.sm_limit_pct || 0, backend: value.partition_backend || "—" }) },
    ]} />
  );
}

function ResolvedLayer({ facts }: { facts: LaunchFacts }) {
  const { t } = useTranslation("deployments");
  const layer = facts.resolved;
  if (layer.status !== "available" || !layer.value) return <UnknownLayer />;
  const value = layer.value;
  return (
    <Facts items={[
      { key: "entrypoint", label: t("instance.launchFacts.field.entrypoint"), value: argvValue(value.entrypoint) },
      { key: "arguments", label: t("instance.launchFacts.field.arguments"), value: argvValue(value.argv) },
      { key: "preStart", label: t("instance.launchFacts.field.preStart"), value: value.pre_start_script ? codeValue(value.pre_start_script) : argvValue(value.pre_start_argv) },
      { key: "environment", label: t("instance.launchFacts.field.environment"), value: codeValue(value.env ?? {}) },
      { key: "mounts", label: t("instance.launchFacts.field.mounts"), value: codeValue(value.mounts ?? []) },
      { key: "dockerArgs", label: t("instance.launchFacts.field.dockerArgs"), value: argvValue(value.docker_args) },
      { key: "modelMount", label: t("instance.launchFacts.field.modelMount"), value: codeValue(value.model_mount) },
      { key: "healthPath", label: t("instance.launchFacts.field.healthPath"), value: codeValue(value.health_path) },
    ]} />
  );
}

function observedTime(value?: number): string {
  return value ? formatTimeSec(value) : "—";
}

function ContainerLayer({ value }: { value: RuntimeContainerObservation }) {
  const { t } = useTranslation("deployments");
  if (value.status !== "observed") return <UnknownLayer reason={value.reason} />;
  return (
    <Facts items={[
      { key: "nodeCollected", label: t("instance.launchFacts.field.nodeCollected"), value: observedTime(value.observed_at_unix_ms) },
      { key: "containerId", label: t("instance.launchFacts.field.containerId"), value: codeValue(value.container_id) },
      { key: "imageId", label: t("instance.launchFacts.field.imageId"), value: codeValue(value.image_id) },
      { key: "entrypoint", label: t("instance.launchFacts.field.entrypoint"), value: argvValue(value.entrypoint) },
      { key: "arguments", label: t("instance.launchFacts.field.arguments"), value: argvValue(value.cmd) },
      { key: "processPathArgs", label: t("instance.launchFacts.field.processPathArgs"), value: argvValue([value.path || "", ...value.args].filter(Boolean)) },
      { key: "containerConfigEnv", label: t("instance.launchFacts.field.containerConfigEnv"), value: codeValue(value.env) },
      { key: "mounts", label: t("instance.launchFacts.field.mounts"), value: codeValue(value.mounts) },
      { key: "devices", label: t("instance.launchFacts.field.devices"), value: codeValue(value.devices) },
      { key: "runtimeNetwork", label: t("instance.launchFacts.field.runtimeNetwork"), value: [value.runtime_name, value.network_mode].filter(Boolean).join(" · ") || "—" },
    ]} />
  );
}

function ImageLayer({ value }: { value: RuntimeImageObservation }) {
  const { t } = useTranslation("deployments");
  if (value.status !== "observed") return <UnknownLayer reason={value.reason} />;
  return (
    <Facts items={[
      { key: "nodeCollected", label: t("instance.launchFacts.field.nodeCollected"), value: observedTime(value.observed_at_unix_ms) },
      { key: "imageId", label: t("instance.launchFacts.field.imageId"), value: codeValue(value.image_id) },
      { key: "entrypoint", label: t("instance.launchFacts.field.entrypoint"), value: argvValue(value.entrypoint) },
      { key: "arguments", label: t("instance.launchFacts.field.arguments"), value: argvValue(value.cmd) },
      { key: "imageConfigEnv", label: t("instance.launchFacts.field.imageConfigEnv"), value: codeValue(value.env) },
      { key: "volumes", label: t("instance.launchFacts.field.volumes"), value: codeValue(value.volumes) },
    ]} />
  );
}

function ProcessLayer({ value }: { value: RuntimeProcessObservation }) {
  const { t } = useTranslation("deployments");
  if (value.status !== "observed") return <UnknownLayer reason={value.reason} />;
  return (
    <Facts items={[
      { key: "nodeCollected", label: t("instance.launchFacts.field.nodeCollected"), value: observedTime(value.observed_at_unix_ms) },
      { key: "pid", label: t("instance.launchFacts.field.pid"), value: value.pid || "—" },
      { key: "processIdentity", label: t("instance.launchFacts.field.processIdentity"), value: codeValue(value.identity) },
      { key: "processCommand", label: t("instance.launchFacts.field.processCommand"), value: argvValue(value.argv) },
      { key: "processEnv", label: t("instance.launchFacts.field.processEnv"), value: codeValue(value.env ?? {}) },
    ]} />
  );
}

function FactsBody({ facts, refresh }: { facts: LaunchFacts; refresh: () => void }) {
  const { t } = useTranslation("deployments");
  const relation = facts.runtime_observation_relation;
  return (
    <div className="flex flex-col gap-3">
      <div className="inline-flex items-center gap-2 flex-wrap">
        <span>{t("instance.launchFacts.relation.label")}</span>
        {statusTag(relation.status, t(`instance.launchFacts.relation.${relation.status}`, { defaultValue: relation.status }))}
        {relation.reason ? <span className="text-fg-muted">{t(`instance.launchFacts.reason.${relation.reason}`, { defaultValue: relation.reason })}</span> : null}
        <span className="text-fg-muted">{t("instance.launchFacts.serverReceived", { time: formatTime(facts.runtime_observation_received_at) })}</span>
        <Button size="sm" variant="tertiary" onClick={refresh}>{t("instance.launchFacts.refresh")}</Button>
      </div>
      <span className="text-fg-muted">{t("instance.launchFacts.comparisonHint")}</span>
      <Accordion type="multiple">
        {[
          { key: "intent", label: <LayerHeading title={t("instance.launchFacts.layer.intent")} status={facts.intent.status} />, children: <IntentLayer facts={facts} /> },
          { key: "resolved", label: <LayerHeading title={t("instance.launchFacts.layer.resolved")} status={facts.resolved.status} />, children: <ResolvedLayer facts={facts} /> },
          { key: "container", label: <LayerHeading title={t("instance.launchFacts.layer.container")} status={facts.runtime_observation.container.status} reason={facts.runtime_observation.container.reason} />, children: <ContainerLayer value={facts.runtime_observation.container} /> },
          { key: "image", label: <LayerHeading title={t("instance.launchFacts.layer.image")} status={facts.runtime_observation.image.status} reason={facts.runtime_observation.image.reason} />, children: <ImageLayer value={facts.runtime_observation.image} /> },
          { key: "process", label: <LayerHeading title={t("instance.launchFacts.layer.process")} status={facts.runtime_observation.process.status} reason={facts.runtime_observation.process.reason} />, children: <ProcessLayer value={facts.runtime_observation.process} /> },
        ].map(({ key, label, children }) => (
          <AccordionItem key={key} value={key}>
            <AccordionTrigger>{label}</AccordionTrigger>
            <AccordionContent>{children}</AccordionContent>
          </AccordionItem>
        ))}
      </Accordion>
    </div>
  );
}

export default function InstanceLaunchFacts({ uuid, expanded }: { uuid: string; expanded: boolean }) {
  const { t } = useTranslation("deployments");
  const [state, setState] = useState<LoadState>("idle");
  const [facts, setFacts] = useState<LaunchFacts | null>(null);
  const requestID = useRef(0);

  const load = useCallback(() => {
    const currentRequest = ++requestID.current;
    setState("loading");
    api.instanceLaunchFacts(uuid).then((next) => {
      if (requestID.current !== currentRequest) return;
      setFacts(next);
      setState("ready");
    }).catch(() => {
      if (requestID.current !== currentRequest) return;
      setState("error");
    });
  }, [uuid]);

  useEffect(() => {
    requestID.current += 1;
    setFacts(null);
    setState("idle");
  }, [uuid]);

  useEffect(() => {
    if (expanded && state === "idle") load();
  }, [expanded, load, state]);

  if (!expanded) return null;
  if (state === "loading") {
    const label = t("instance.launchFacts.loading");
    return (
      <div role="status" aria-label={label} style={{ textAlign: "center", padding: 16 }}>
        <span aria-hidden="true"><Spinner label={label} /></span>
      </div>
    );
  }
  if (state === "error") {
    return <Alert type="error" showIcon message={t("instance.launchFacts.error")} action={<Button size="sm" variant="tertiary" onClick={load}>{t("instance.launchFacts.retry")}</Button>} />;
  }
  return facts ? <FactsBody facts={facts} refresh={load} /> : null;
}
