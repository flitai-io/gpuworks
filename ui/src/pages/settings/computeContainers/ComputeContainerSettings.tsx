import { useCallback, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { apiErrorText } from "../../../apiError";
import { computeContainerApi, type ComputeContainerPolicy, type ComputeContainerPolicyChange } from "../../../computeContainerApi";
import { Button } from "../../../components/ui/button";
import { Skeleton } from "../../../components/ui/skeleton";
import { Notice } from "../../../ui-kit/Notice";
import EntryCard from "./EntryCard";
import EnvCard from "./EnvCard";
import ImageRepositoryCard from "./ImageRepositoryCard";
import KeepingCard from "./KeepingCard";
import NetworkCard from "./NetworkCard";
import OpenNodesCard from "./OpenNodesCard";
import PrivilegedCard from "./PrivilegedCard";
import SharedDirsCard from "./SharedDirsCard";
import SizeCard from "./SizeCard";

/** The compute containers category: one policy, read once, that each card changes its own part of. */
export default function ComputeContainerSettings() {
  const { t: tCommon } = useTranslation("common");
  const [policy, setPolicy] = useState<ComputeContainerPolicy | null>(null);
  const [error, setError] = useState("");
  const refresh = useCallback(() => {
    computeContainerApi.policy().then((next) => { setPolicy(next); setError(""); }, (cause: unknown) => setError(apiErrorText(tCommon, cause)));
  }, [tCommon]);
  useEffect(refresh, [refresh]);
  const save = useCallback(async (change: ComputeContainerPolicyChange) => {
    const next = await computeContainerApi.setPolicy(change);
    setPolicy(next);
    return next;
  }, []);
  if (!policy) {
    return error ? <Notice tone="danger" role="alert" title={error} action={<Button onClick={refresh}>{tCommon("actions.retry")}</Button>} /> : <Skeleton className="h-40 w-full" />;
  }
  const props = { policy, save };
  return (
    <>
      <div id="compute-container-nodes"><OpenNodesCard {...props} /></div>
      <div id="compute-container-privileged"><PrivilegedCard {...props} /></div>
      <div id="compute-container-entry"><EntryCard {...props} refresh={refresh} /></div>
      <div id="compute-container-size"><SizeCard {...props} /></div>
      <div id="compute-container-network"><NetworkCard {...props} /></div>
      <div id="compute-container-env"><EnvCard {...props} /></div>
      <div id="compute-container-keeping"><KeepingCard {...props} /></div>
      <div id="compute-container-repository"><ImageRepositoryCard {...props} /></div>
      <div id="compute-container-shared"><SharedDirsCard /></div>
    </>
  );
}
