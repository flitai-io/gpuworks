import { useEffect, useState } from "react";
import { api } from "../../api";
import { useIsAdmin } from "../../components/useIsAdmin";
import type { BackgroundDebugState } from "../../diagnosticsApi";
import BackgroundDebugSettings from "./BackgroundDebugSettings";
import DebugSessionCard from "./DebugSessionCard";
import DiagnosticsBundleCard from "./DiagnosticsBundleCard";

export default function DiagnosticSettingsCards() {
  const isAdmin = useIsAdmin();
  const [policy, setPolicy] = useState<BackgroundDebugState | null>(null);
  const [error, setError] = useState<Error | null>(null);
  useEffect(() => {
    if (!isAdmin || error || (policy && !policy.local_apply_failed)) return;
    let active = true;
    const load = () => api.backgroundDebugPolicy().then(
      saved => { if (active) setPolicy(saved); },
      e => { if (active) { setPolicy(null); setError(e); } },
    );
    const timer = policy ? setTimeout(load, 5000) : undefined;
    if (!policy) void load();
    return () => { active = false; clearTimeout(timer); };
  }, [isAdmin, error, policy]);
  return <>
    <DiagnosticsBundleCard />
    <DebugSessionCard />
    <BackgroundDebugSettings isAdmin={isAdmin} policy={policy}
      failure={error ? { error, retry: () => setError(null) } : undefined}
      onSaved={saved => { setPolicy(saved); setError(null); }} />
  </>;
}
