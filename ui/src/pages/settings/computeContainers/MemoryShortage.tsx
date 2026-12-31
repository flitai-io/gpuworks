import { useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { computeContainerApi, type ComputeContainerOffer, type ComputeContainerPolicy } from "../../../computeContainerApi";
import { Notice } from "../../../ui-kit/Notice";

const SHOWN = 5;

/** The open nodes whose memory runs out before their GPUs do at the policy's ratio. Only a hint: when it cannot be read, nothing is said. */
export default function MemoryShortage({ policy }: { policy: ComputeContainerPolicy }) {
  const { t } = useTranslation("settings");
  const [offers, setOffers] = useState<ComputeContainerOffer[]>([]);
  useEffect(() => {
    let live = true;
    computeContainerApi.offers().then(({ items }) => { if (live) setOffers(items); }, () => { if (live) setOffers([]); });
    return () => { live = false; };
  }, [policy]);
  const short = offers.flatMap((offer) => offer.nodes.filter((node) => node.gpus_by_memory < node.gpus.length).map((node) => ({ ...node, model: offer.model })));
  if (short.length === 0) return null;
  return (
    <Notice tone="warning" title={t("computeContainers.size.short.title")}>
      {short.slice(0, SHOWN).map((node) => <div key={`${node.uuid}/${node.model}`}>{t("computeContainers.size.short.one", { node: node.name, model: node.model, usable: node.gpus_by_memory, total: node.gpus.length })}</div>)}
      {short.length > SHOWN && <div>{t("computeContainers.size.short.more", { count: short.length - SHOWN })}</div>}
    </Notice>
  );
}
