import { APIError } from "../../apiError";
import type { ComputeContainerSize, GPURequest, StartOption } from "../../computeContainerApi";

/** The `start_options` of a refusal, empty for any other error. */
export function startOptionsOf(error: unknown): StartOption[] {
  const options = error instanceof APIError ? error.body?.start_options : undefined;
  return Array.isArray(options) ? (options as StartOption[]) : [];
}

/**
 * The same request changed as a start option says. Waiting keeps the cards
 * asked for; the other choices let the server place them, so no node or card
 * index is carried over, and a size meant for the other cards neither.
 */
export function applyStartOption<T extends { gpu?: GPURequest; size?: Partial<ComputeContainerSize>; wait?: boolean }>(request: T, option: StartOption): T {
  if (option.kind === "wait") return { ...request, wait: true };
  const gpu: GPURequest = option.kind === "cpu_only" ? { count: 0 } : { model: option.model, count: option.count ?? 0 };
  return { ...request, gpu, size: undefined, wait: false };
}
