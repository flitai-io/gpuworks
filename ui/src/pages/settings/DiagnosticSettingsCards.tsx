import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { api } from "../../api";
import { apiErrorText } from "../../apiError";
import type { BackgroundDebugState } from "../../diagnosticsApi";
import { Button } from "../../components/ui/button";
import { Notice } from "../../ui-kit/Notice";
import BackgroundDebugSettings from "./BackgroundDebugSettings";
import DebugSessionCard from "./DebugSessionCard";
import DiagnosticsBundleCard from "./DiagnosticsBundleCard";

export default function DiagnosticSettingsCards() {
  const { t } = useTranslation("common");
  const [policy, setPolicy] = useState<BackgroundDebugState | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let active = true;
    setError(null);
    api.backgroundDebugPolicy().then(
      saved => { if (active) setPolicy(saved); },
      e => { if (active) setError(e); },
    );
    return () => { active = false; };
  }, [attempt]);
  return <div id="diagnostics" className="flex w-full flex-col gap-4">
    {error
      ? <Notice tone="danger" title={t("settings:diagnostics.background.loadFailed")} action={<Button onClick={() => setAttempt(attempt + 1)}>{t("actions.retry")}</Button>}>{apiErrorText(t, error)}</Notice>
      : <BackgroundDebugSettings policy={policy} onSaved={setPolicy} />}
    <DiagnosticsBundleCard />
    <div id="timed-debug"><DebugSessionCard /></div>
  </div>;
}
