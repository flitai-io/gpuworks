import type { TFunction } from "i18next";
import { formatGPUCapacity } from "../../gpuMemory";
import type { GPU } from "../../api";
import { gpuStateReason } from "../../components/GPUHealth";
import { cardKey, cardOrdinal } from "../../nodes/cardIdentity";
import { gpuPickable, gpuResourceHint, gpuTemplateMismatch, type GPUResourceContext } from "./gpuResourceHint";

/**
 * The options of a GPU multi-select for one node. Every card is listed so
 * the operator sees the whole node; one that cannot be picked (no device
 * number, or the server says it takes no work and cannot host this request)
 * is greyed with the reason.
 * Evaluated numbered cards keep their index so an invalidated selection
 * remains removable. Unnumbered cards retain their own distinct keys.
 */
export function gpuSelectOptions(gpus: GPU[] | undefined, tc: TFunction, context?: GPUResourceContext): { value: number | string; label: string; disabled: boolean }[] {
  return (gpus ?? []).map((gpu) => {
    const pickable = gpuPickable(gpu, context);
    const reason = pickable ? gpuResourceHint(gpu, context)?.text : gpuTemplateMismatch(gpu, context) ?? gpuStateReason(tc, gpu);
    const label = `GPU ${cardOrdinal(gpu)} · ${gpu.name}`;
    const base = gpu.physical_function_bdf ? `${label} · PF ${gpu.physical_function_bdf}` : label;
    return {
      value: pickable || (context && gpu.index >= 0) ? gpu.index : cardKey(gpu),
      label: reason ? `${base} · ${reason}` : base,
      disabled: !pickable && !context?.selected?.includes(gpu.index),
    };
  });
}

// An SR-IOV VF already has a fixed hardware limit. The software quota
// editor only applies to devices that can be subdivided by the runtime.
export function nativeSliceLabel(cards: GPU[] | undefined, selected: number[] | undefined, t: TFunction): string | undefined {
  if (selected?.length !== 1) return undefined;
  const card = cards?.find((gpu) => gpu.index === selected[0]);
  if (!card?.physical_function_bdf) return undefined;
  return t("resource.nativeVF", {
    capacity: formatGPUCapacity(card, (bytes) => `${bytes / 1024 ** 3} GiB`),
    parent: card.physical_function_bdf,
  });
}
