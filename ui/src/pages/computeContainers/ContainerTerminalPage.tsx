import { Suspense, lazy, useEffect, useMemo, useState } from "react";
import { useParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import { computeContainerApi } from "../../computeContainerApi";
import { apiResponseError } from "../../apiError";
import { useBranding } from "../../branding";
import { Spinner } from "../../ui-kit/Spinner";

// xterm is large, so it loads only when a terminal is opened.
const NodeTerminal = lazy(() => import("../../components/NodeTerminal"));

/** The full-viewport terminal of one container, opened in its own tab. */
export default function ContainerTerminalPage() {
  const { t } = useTranslation("computeContainers");
  const { productName } = useBranding();
  const { id = "" } = useParams();
  const [name, setName] = useState("");
  const endpoint = useMemo(() => {
    const path = `/api/v1/compute-containers/${encodeURIComponent(id)}/terminal`;
    return {
      path,
      title: t("terminal.label"),
      // A browser cannot read why a WebSocket handshake failed, so a plain GET asks first: 204 or a refusal.
      check: async () => {
        const response = await fetch(path, { credentials: "include" });
        if (!response.ok) throw await apiResponseError(response, `${path}: ${response.status}`);
      },
    };
  }, [id, t]);

  useEffect(() => {
    let live = true;
    // Only for the name; the terminal reports its own errors.
    computeContainerApi.get(id).then((container) => { if (live) setName(container.name); }, () => {});
    return () => { live = false; };
  }, [id]);
  useEffect(() => { document.title = t("terminal.title", { name: name || id, product: productName }); }, [name, id, productName, t]);

  return (
    <div className="terminal-page">
      <Suspense fallback={<div className="terminal-page-loading dark"><Spinner label={t("drawer.loading")} /></div>}>
        <NodeTerminal endpoint={endpoint} hostname={name || id} />
      </Suspense>
    </div>
  );
}
