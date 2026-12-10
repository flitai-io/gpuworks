import { getJSON, sendJSON } from "../http";
import type {
  DeploymentRouting,
  DeploymentRoutingPreview,
  GatewayRoutingPreview,
  GatewayRoutingSettings,
  RoutingControl,
  RoutingOverride,
  RoutingRules,
} from "../routing";

export const routingApi = {
  gatewayRouting: () => getJSON<GatewayRoutingSettings>("/api/v1/gateway-routing"),
  putGatewayRouting: (rules: RoutingRules) => sendJSON<GatewayRoutingSettings>("PUT", "/api/v1/gateway-routing", rules),
  previewGatewayRouting: (rules: RoutingRules) => sendJSON<GatewayRoutingPreview>("POST", "/api/v1/gateway-routing/preview", rules),
  deploymentRouting: (id: number) => getJSON<DeploymentRouting>(`/api/v1/deployments/${id}/routing`),
  putDeploymentRoutingRules: (id: number, override: RoutingOverride) =>
    sendJSON<DeploymentRouting>("PUT", `/api/v1/deployments/${id}/routing/rules`, override),
  previewDeploymentRoutingRules: (id: number, override: RoutingOverride) =>
    sendJSON<DeploymentRoutingPreview>("POST", `/api/v1/deployments/${id}/routing/rules/preview`, override),
  setInstanceRouting: (uuid: string, control: RoutingControl, force = false) =>
    sendJSON<RoutingControl>("PUT", `/api/v1/instances/${encodeURIComponent(uuid)}/routing`, force ? { ...control, force } : control),
};
