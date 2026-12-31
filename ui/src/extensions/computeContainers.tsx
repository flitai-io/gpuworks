import { lazy, Suspense, type ComponentProps, type ComponentType } from "react";
import { useTranslation } from "react-i18next";
import { Spinner } from "../ui-kit/Spinner";

// What the overlay SDK offers of the compute containers page. Each is loaded
// when it is first shown: an overlay is part of the startup bundle, and the
// page's forms are not.

function onDemand<P extends object>(load: () => Promise<{ default: ComponentType<P> }>) {
  const Loaded = lazy(load) as unknown as ComponentType<P>;
  return function OnDemand(props: P) {
    const { t } = useTranslation("common");
    return <Suspense fallback={<Spinner label={t("consoleExtension.loading")} />}><Loaded {...props} /></Suspense>;
  };
}

export const ComputeContainerForm = onDemand(() => import("../pages/computeContainers/ComputeContainerForm"));
export const ComputeContainerAccess = onDemand(() => import("../pages/computeContainers/ContainerAccess"));
export const ComputeContainerLogs = onDemand(() => import("../pages/computeContainers/ContainerLogs"));
export const ComputeContainerPorts = onDemand(() => import("../pages/computeContainers/ContainerPorts"));
export const ComputeContainerSaveImageDialog = onDemand(() => import("../pages/computeContainers/SaveImageDialog"));

export type ComputeContainerFormProps = ComponentProps<typeof ComputeContainerForm>;
