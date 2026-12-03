import { useEffect, useState, type MouseEvent } from "react";
import { Link } from "react-router-dom";
import { Trans, useTranslation } from "react-i18next";
import type { ModelAppOrigin as Origin } from "../../api/models";
import { appsApi } from "../../appsApi";
import { appInstancePath } from "../apps/appEntry";
import { jobRunPath } from "../apps/jobs/jobRunDisplay";

// Which app instance (and which of its job runs) registered a model through
// the platform API. The server says so on the model (`app`); the instance's
// name comes from one read of the instances list, the short id when that
// read is not allowed or the instance is gone.

/** The first characters of an id, as a link's text when no name is known. */
export function shortOriginID(id: string): string {
  return id.length > 8 ? id.slice(0, 8) : id;
}

/** Instance names by id, read once when needed is true; empty until then and on failure. */
export function useAppInstanceNames(needed: boolean): Record<string, string> {
  const [names, setNames] = useState<Record<string, string> | null>(null);
  useEffect(() => {
    if (!needed || names) return;
    let current = true;
    appsApi.instances()
      .then((list) => { if (current) setNames(Object.fromEntries(list.items.map((instance) => [instance.id, instance.name]))); })
      .catch(() => { if (current) setNames({}); });
    return () => { current = false; };
  }, [needed, names]);
  return names ?? {};
}

const stop = (event: MouseEvent) => event.stopPropagation();

/** "Registered by app instance <name> by run <id>", each a link; nothing for a model no app registered. */
export function ModelAppOrigin({ origin, names, compact = false }: { origin?: Origin; names: Record<string, string>; compact?: boolean }) {
  const { t } = useTranslation("models");
  if (!origin?.instance_id) return null;
  const name = names[origin.instance_id] || shortOriginID(origin.instance_id);
  const run = origin.job_run_id;
  const components = {
    instance: <Link to={appInstancePath(origin.instance_id)} title={origin.instance_id} onClick={stop} />,
    run: run ? <Link to={jobRunPath(run)} title={run} onClick={stop} /> : <span />,
  };
  const key = compact ? "appOrigin.short" : "appOrigin.instance";
  return (
    <span className="model-app-origin">
      <Trans t={t} i18nKey={key} values={{ name }} components={components} />
      {run && <>{" "}<Trans t={t} i18nKey="appOrigin.run" values={{ run: shortOriginID(run) }} components={components} /></>}
    </span>
  );
}
