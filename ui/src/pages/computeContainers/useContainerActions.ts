import { useState } from "react";
import { useTranslation } from "react-i18next";
import { APIError, apiErrorText } from "../../apiError";
import { computeContainerApi, type ComputeContainer, type ComputeContainerStartRequest, type StartOption } from "../../computeContainerApi";
import { message } from "../../ui-kit/feedback";
import { applyStartOption, startOptionsOf } from "./startOptions";

/** A start refused for want of cards, with what the server offers instead. */
export type RefusedStart = { container: ComputeContainer; request: ComputeContainerStartRequest; options: StartOption[]; reason: string };

/** The calls that change a container, shared by the list's rows and the drawer. */
export function useContainerActions(changed: () => void) {
  const { t: tCommon } = useTranslation("common");
  const [pending, setPending] = useState<string | null>(null);
  const [refused, setRefused] = useState<RefusedStart | null>(null);

  const run = async (id: string, call: () => Promise<unknown>) => {
    setPending(id);
    try {
      await call();
      changed();
      return true;
    } catch (error) {
      message.error(apiErrorText(tCommon, error));
      return false;
    } finally {
      setPending(null);
    }
  };

  /** Offers the other ways when there are no cards; any other refusal is the caller's to show. */
  const tryStart = async (container: ComputeContainer, request: ComputeContainerStartRequest = {}) => {
    setPending(container.id);
    try {
      await computeContainerApi.start(container.id, request);
      setRefused(null);
      changed();
    } catch (error) {
      const options = startOptionsOf(error);
      if (error instanceof APIError && options.length) setRefused({ container, request, options, reason: apiErrorText(tCommon, error) });
      else {
        setRefused(null);
        throw error;
      }
    } finally {
      setPending(null);
    }
  };
  const start = (container: ComputeContainer, request?: ComputeContainerStartRequest) =>
    tryStart(container, request).catch((error: unknown) => { message.error(apiErrorText(tCommon, error)); });

  return {
    pending,
    refused,
    dismiss: () => setRefused(null),
    start,
    tryStart,
    chooseOption: (option: StartOption) => (refused ? start(refused.container, applyStartOption(refused.request, option)) : Promise.resolve()),
    stop: (id: string) => run(id, () => computeContainerApi.stop(id)),
    restart: (id: string) => run(id, () => computeContainerApi.restart(id)),
    remove: (id: string) => run(id, () => computeContainerApi.remove(id)),
  };
}

export type ContainerActions = ReturnType<typeof useContainerActions>;
