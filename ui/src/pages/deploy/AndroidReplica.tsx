import { useState } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router-dom";
import { api, usePolling, type AndroidTemplate, type Model, type Node } from "../../api";
import { apiErrorText } from "../../apiError";
import { Button } from "../../components/ui/button";
import NodePicker from "../../nodes/NodePicker";
import HealthCheckFields from "./HealthCheckFields";

type Props = {
  vendor: string;
  model: Model;
  profile: AndroidTemplate;
  health: () => { health_check?: boolean; health_check_threshold_sec?: number };
};

export function AndroidReplica({ vendor, profile, model, health }: Props) {
  const { t } = useTranslation("deploy");
  const { t: common } = useTranslation("common");
  const navigate = useNavigate();
  const [node, setNode] = useState<string>();
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const deployments = usePolling(() => node
    ? api.deploymentsPage({ page: 1, page_size: 10, q: node })
    : Promise.resolve(null), 10000, [node]);
  const engine = profile.engine.toLowerCase();
  const existing = deployments.data?.items.find(item => item.node_uuid === node && item.engine === engine);
  const unavailable = (candidate: Node) => !candidate.android_models?.includes(profile.id);
  async function create() {
    if (!node || pending) return;
    setPending(true);
    setError("");
    try {
      const result = await api.createDeployment({
        model_id: model.id, node_uuid: node, engine, template_spec_name: profile.id, replicas: 1, ...health(),
      });
      navigate("/deployments?deployment=" + result.id);
    } catch (reason) {
      setError(apiErrorText(common, reason));
    } finally {
      setPending(false);
    }
  }
  return <div className="grid gap-3">
    <strong>{profile.name} · {profile.engine} · {profile.arch_id}</strong>
    <label htmlFor="native-node">{t("workbench.node.selectNodeAndGpu")}</label>
    <NodePicker id="native-node" value={node} disabled={pending} allowClear
      filter={{ state: ["online"], label: ["gpuworks.ai/vendor=" + vendor] }}
      optionDisabled={unavailable} optionTitle={item => unavailable(item) ? t("android.empty") : ""}
      placeholder={t("workbench.node.placeholder")} notFoundContent={t("android.empty")}
      onChange={value => { setNode(typeof value === "string" ? value : undefined); setError(""); }} />
    {existing
      ? <Button onClick={() => navigate("/deployments?deployment=" + existing.id)}>{t("android.manage")}</Button>
      : <>
        <HealthCheckFields healthCheckable={model.android_health_checkable} />
        <Button disabled={!node || pending || deployments.loading || !!deployments.error} onClick={create}>{t("android.create")}</Button>
      </>}
    {(deployments.error || error) && <div role="alert">{deployments.error ? apiErrorText(common, deployments.error) : error}</div>}
  </div>;
}
