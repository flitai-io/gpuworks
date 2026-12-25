import type { BackgroundDebugPolicy, BackgroundDebugState, DebugSessionStart, DebugSessionState, DiagnosticsBundle, DiagnosticsBundleStart, DiagnosticsBundles } from "../../diagnosticsApi";
import { getJSON, sendJSON } from "../http";

export const diagnosticsApi = {
  backgroundDebugPolicy: () => getJSON<BackgroundDebugState>("/api/v1/diagnostics/background-policy"),
  saveBackgroundDebugPolicy: (body: BackgroundDebugPolicy) => sendJSON<BackgroundDebugState>("PUT", "/api/v1/diagnostics/background-policy", body),
  diagnosticRequestScope: (from: string, to: string) =>
    getJSON<{ deployment_ids: number[] }>(`/api/v1/diagnostics/request-scope?${new URLSearchParams({ from, to })}`),
  debugSession: () => getJSON<DebugSessionState>("/api/v1/diagnostics/debug-session"),
  startDebugSession: (body: DebugSessionStart) => sendJSON<DebugSessionState>("POST", "/api/v1/diagnostics/debug-session", body),
  stopDebugSession: () => sendJSON<DebugSessionState>("DELETE", "/api/v1/diagnostics/debug-session"),
  diagnosticsBundles: () => getJSON<DiagnosticsBundles>("/api/v1/diagnostics/bundles"),
  /** The server's default selection for a new collection; asked once, not with the polled list. */
  diagnosticsSuggestedScope: () => getJSON<DiagnosticsBundles>("/api/v1/diagnostics/bundles?include=suggested_scope").then((v) => v.suggested_scope),
  diagnosticsBundle: (id: string) => getJSON<DiagnosticsBundle>(`/api/v1/diagnostics/bundles/${encodeURIComponent(id)}`),
  startDiagnosticsBundle: (body: DiagnosticsBundleStart) => sendJSON<DiagnosticsBundle>("POST", "/api/v1/diagnostics/bundles", body),
};
