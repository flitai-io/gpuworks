import { MemoryRouter } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { Deployment, Instance, ModelPage, NodeFacets } from "@/api";
import { DeployForm, useDeployForm } from "@/ui-kit/form/DeployForm";
import ModelPicker, { MODEL_PICKER_PAGE_SIZE } from "@/pages/deploy/ModelPicker";
import DeployFeatureChoice from "@/pages/deploy/DeployFeatureChoice";
import DeployWeightSourceFields from "@/pages/deploy/DeployWeightSourceFields";
import DeployImageRow from "@/pages/deploy/DeployImageRow";
import ReplicaCascade from "@/pages/ReplicaCascade";
import { deploymentReplicaGroups } from "@/pages/replicaGroups";
import type { Column } from "@tanstack/react-table";
import { ColumnFilter } from "@/ui-kit/ColumnFilter";
import SettingsSearchBox from "@/pages/settings/SettingsSearchBox";
import { SSHKeySelect } from "@/pages/computeContainers/SSHKeySelect";
import NodeRequirementsSelect from "@/pages/settings/pull/NodeRequirementsSelect";
import "@/theme/palette.generated.css";
import "@/pages/deploy/deployWizard.css";
import "@/pages/deploy/deployWizardResponsive.css";
import { Sample, full, words } from "./sample";

const noop = () => {};
const ids = Array.from({ length: MODEL_PICKER_PAGE_SIZE }, (_, i) => i + 1);
const revision = "0123456789abcdef0123456789abcdef01234567";
const createdAt = "2026-12-01T00:00:00Z";
const items = ids.map(id => ({
  id, name: (`${id}-` + words.long.repeat(10)).slice(0, 256), source: id % 2 ? "huggingface" : "modelscope",
  source_id: `team/production-model-${id}`, revision: id % 3 ? revision : "", arch: "llama", quant_label: "FP16",
  weight_gib: 16, created_at: createdAt, presence: {
    ready_nodes: id % 3 ? 1000 : 0, cached_nodes: 0, ready_storages: 12, in_flight: 0, in_flight_percent: 0, failed: 0,
  },
}));
const facets: NodeFacets = {
  total: 1000, gpus: [], system_labels: [],
  labels: [{ key: "region", values: ids.map(id => ({ value: id % 2 ? `west-${id}` : `production-accelerator-cluster-${id}`, nodes: 20 })) }],
};

export function installOptionData() {
  window.fetch = async (input, init) => {
    const request = new Request(input, init);
    const { pathname, searchParams } = new URL(request.url);
    if (request.method === "GET" && pathname === "/api/v1/models") {
      const page = Number(searchParams.get("page")), page_size = Number(searchParams.get("page_size"));
      const q = searchParams.get("q")?.toLowerCase() ?? "";
      const matches = items.filter(item => item.name.toLowerCase().includes(q));
      return Response.json({
        page, page_size, total: matches.length, items: matches.slice((page - 1) * page_size, page * page_size),
        summary: { registered: items.length, ready_files: items.length, sources: 2, weight_gib: 16 * items.length },
        batch_delete_limit: 100, batch_delete_filter_selectable: true,
      } satisfies ModelPage);
    }
    if (request.method === "GET" && pathname === "/api/v1/nodes/facets") return Response.json(facets);
    console.error("Unexpected gallery request", request.method, pathname);
    return Response.json({ error: "Unexpected gallery request" }, { status: 404 });
  };
}

const nodeFilter = { getFilterValue: () => ["2"], setFilterValue: noop } as unknown as Column<unknown, unknown>;
const nodeNames = ids.map(id => ({
  value: String(id), label: id % 3 === 0 ? `node-${id}` : id % 3 === 1 ? `${id} ${words.long}` : `gpu${id}${"productionacceleratorcluster".repeat(3)}`,
}));
const sshKeys = ids.map(id => ({
  id, name: id % 2 ? `laptop-${id}` : `${id}-${words.long}`, public_key: "", created_at: createdAt,
  fingerprint: `SHA256:${"uNiVztksCsDhcc0u9e8BgrJXVGDcLZ5"}${String(id).padStart(12, "0")}`,
}));
const targets = ids.map(id => ({
  key: `storage:${id}`, storage_id: id, storage_type: "nfs", label: `Production model repository in region ${id} — ${words.long}`,
  reason: "writable", recommended: id === 1,
}));
const options = ids.map(id => ({
  image: `gpuworks/gpuworks-runner:cuda13.0-sglang0.5.21-r${id}`, reason: "catalog", compatible: true,
  engine: "sglang", engine_version: "0.5.21",
}));
const settings = ids.map(id => ({
  anchor: `setting-${id}`, title: `${id} ${words.long}`, path: ["Deployment settings", words.long], terms: ["GPU memory utilization"],
}));

// Render both pickers through their owner so the badges and status text stay in sync.
const instances: Instance[] = ids.map(id => ({
  uuid: `${String(id).padStart(8, "0")}-1234-4321-a123-123456789abc`, deployment_id: 1, node_uuid: `node-${id}`,
  state: id % 2 ? "running" : "optimizing", gpu_indexes: [0], ports: [8000], api_port: 8000,
  image: options[0].image, message: "", sleep_level: 0, replica: { index: id - 1 },
}));
const dep: Deployment = {
  id: 1, name: words.long, model_id: 1, model_name: items[0].name, engine: "sglang", node_uuid: "", served_name: "model",
  desired_state: "active", runtime_state: "running", sleepable: false, replicas: instances.length, instances,
  health: { status: "off", threshold_sec: 60, last: null, recent_mean_ms: null, recent_ok: 0, recent: [] },
  template_deviated: false, tokenize_enabled: false, priority_scheduling: false, created_at: createdAt, wake_wait_limit_sec: 0,
  yield_policy_eligible: { ok: false }, schedule_capabilities: { sleep: { ok: false }, wake: { ok: false }, replicas: [] },
  health_checkable: false,
};
const replicas = deploymentReplicaGroups(dep);

function Records() {
  return <ReplicaCascade dep={dep} replicas={replicas} replica={replicas[0]} filter="all" visible={instances}
    current={instances[0]} onChanged={noop} onFilter={noop} onInstance={noop} onReplica={noop} />;
}

export function OptionSamples() {
  const form = useDeployForm();
  const { t } = useTranslation("deployments");
  return <MemoryRouter>
    <Sample id="options/model" open><div style={full}><ModelPicker ariaLabel={words.name} /></div></Sample>
    <DeployForm form={form}>
      <Sample id="options/feature" open><div style={full}>
        <DeployFeatureChoice spec={{ key: "enable_dp_attention_local_control_broadcast", type: "boolean",
          label: { zh: "本地控制广播", en: "Local control broadcast" },
          flag: "--enable-distributed-attention-local-control-broadcast-for-prefill-workers",
          flag_off: "--disable-distributed-attention-local-control-broadcast-for-prefill-workers" }} />
      </div></Sample>
      <Sample id="options/storage" open width={560}><div style={full}><DeployWeightSourceFields acquisition={{ targets }} /></div></Sample>
      <Sample id="options/image" open width={650}><div style={full}><DeployImageRow acquisition={{ image: { image: options[0].image, options } }} /></div></Sample>
    </DeployForm>
    <Sample id="options/replica" open triggerLabel={t("detailLayout.switchReplica")} width={640}><Records /></Sample>
    <Sample id="options/instance" open triggerLabel={t("detail.switchInstance")} width={640}><Records /></Sample>
    <Sample id="options/settings" open query="GPU"><div style={full}><SettingsSearchBox items={settings} onPick={noop} /></div></Sample>
    <Sample id="options/detail" open input><div style={full}>
      <NodeRequirementsSelect ariaLabel={words.name} value={[]} onChange={noop} />
    </div></Sample>
    <Sample id="options/ssh-key" open input><div style={full}>
      <SSHKeySelect aria-label={words.name} keys={sshKeys} value={[]} onChange={noop} onAdded={noop} />
    </div></Sample>
    <Sample id="options/column-filter" open>
      <ColumnFilter column={nodeFilter} title={words.name} options={nodeNames} clearLabel={words.stopped} search={words.name} />
    </Sample>
  </MemoryRouter>;
}
