import { createRoot } from "react-dom/client";
import { createInstance } from "i18next";
import { I18nextProvider } from "react-i18next";
import { MemoryRouter } from "react-router-dom";
import { api } from "../../src/api";
import ResourceTable from "../../src/components/resourceTable/ResourceTable";
import { DataTable, useDataTable } from "../../src/components/ui/data-table";
import common from "../../src/i18n/locales/zh/common.json";
import kubernetes from "../../src/i18n/locales/zh/kubernetes.json";
import providers from "../../src/i18n/locales/zh/providers.json";
import KubeClusterOperationModal from "../../src/pages/kubernetes/KubeClusterOperationModal";
import KubeRolloutStatus from "../../src/pages/kubernetes/KubeRolloutStatus";
import ProviderResources from "../../src/pages/platforms/ProviderResources";
import { list } from "../helpers/listPage";
import { account, instance, kubeEntry, zstackKind } from "../helpers/platformFixtures";

const nodes = Array.from({ length: 10 }, (_, i) => ({ name: `node-${i}` }));
const nodeColumns = [{ accessorKey: "name", header: "Name" }];

function ScrollableDataTable() {
  const { table } = useDataTable({ data: nodes, columns: nodeColumns });
  return <DataTable table={table} scrollAreaMaxHeight={120} showPagination={false} />;
}

function table() {
  switch (location.pathname) {
    case "/data-table":
      return <ScrollableDataTable />;
    case "/resources":
      // At 18px the row starts at 38.5px and is 58.5px tall. Rounding each
      // measurement separately puts the bottom of its highlight 1px past the table.
      return <ResourceTable tableId="hover-layout" rowKey="name" data={[{ name: "last row" }]}
        columns={[{ key: "name", title: "Name", width: 1400, render: (_, row) => row.name }]}
        onRow={() => ({ style: { height: "3.25rem" } })} pagination={false} columnSettings={false} />;
    case "/provider":
      api.providerInstances = async () => list(Array.from({ length: 5 }, (_, i) => instance({
        external_id: `vm-${i}`, name: i % 3 === 0 ? `VM ${i}` : "",
        public_ip: "", ssh_connections: [], actions: [],
      })));
      return <ProviderResources provider={account(1, "Test account", "zstack")} kindInfo={zstackKind}
        refreshKey="1" entries={{}} onEntriesChanged={() => {}} admin />;
    case "/operation":
      api.kubeClusterOperation = async (_uuid, _op, dryRun) => ({
        dry_run: dryRun,
        results: Array.from({ length: 10 }, (_, i) => ({
          kind: ["DaemonSet", "ServiceAccount", "RoleBinding"][i % 3],
          namespace: "test-ns", name: `object-${i}`, action: "delete",
          reason: i % 3 === 0 ? "test operation details" : undefined,
        })),
      });
      return <KubeClusterOperationModal cluster={kubeEntry()} op="remove" onClose={() => {}} />;
    case "/rollout":
      api.kubeRollout = async () => ({
        done: true, desired: 3,
        rows: Array.from({ length: 3 }, (_, i) => ({
          node: `node-${i}`, pod: `pod-${i}`, code: "Ready", detail: i === 0 ? "node detail" : undefined,
        })),
      });
      return <KubeRolloutStatus uuid="test-cluster" />;
    default:
      throw new Error(`Unknown table fixture: ${location.pathname}`);
  }
}

const i18n = createInstance();
i18n.init({ lng: "zh", resources: { zh: { common, kubernetes, providers } }, defaultNS: "common" }).then(() => {
  createRoot(document.getElementById("root")!).render(
    <I18nextProvider i18n={i18n}><MemoryRouter>{table()}</MemoryRouter></I18nextProvider>,
  );
});
