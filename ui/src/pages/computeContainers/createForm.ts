import { z } from "zod";
import type { TFunction } from "i18next";
import type { ComputeContainer, ComputeContainerCreateRequest, ComputeContainerMoveRequest, ComputeContainerOffer, ComputeContainerOffers, ComputeContainerStartRequest, OfficialImage } from "../../computeContainerApi";
import { portRequest, type PortDraft } from "./PortFields";
import { GIB } from "./volumeDisplay";
import { limitRequest } from "./VolumeLimitFields";

export type CreateValues = {
  name: string;
  image: string;
  webPassword: string;
  /** What runs besides SSH: nothing, or `command`. */
  launch: "none" | "command";
  command: string;
  /** What the image runs by itself, which `command` starts out as; empty while unknown. */
  imageCommand: string;
  sshKeyIds: string[];
  privileged: boolean;
  /** offerKey of the chosen GPU model. */
  model: string;
  count: number | null;
  /** Empty lets the server choose. */
  node: string;
  gpuIndexes: string[];
  /** Empty is the site's own size. */
  cpuCores: number | null;
  memoryGiB: number | null;
  /** `own` is a new one on each machine of several containers. */
  volumeMode: "new" | "existing" | "own" | "none";
  volumeName: string;
  storageId: string;
  limitGiB: number | null;
  /** null is the site's own way. */
  hardLimit: boolean | null;
  volumeId: string;
  mounts: string[];
  ports: PortDraft[];
  env: { name: string; value: string }[];
  sshUser: string;
};

export const offerKey = (offer: Pick<ComputeContainerOffer, "vendor" | "model">) => `${offer.vendor}/${offer.model}`;

export const officialImage = (images: OfficialImage[], image: string) => images.find((item) => item.image === image.trim());

export const createDefaults = (image = ""): CreateValues => ({
  name: "", image, webPassword: "", launch: "none", command: "", imageCommand: "", sshKeyIds: [], privileged: false, model: "", count: 1, node: "", gpuIndexes: [], cpuCores: null, memoryGiB: null,
  volumeMode: "new", volumeName: "", storageId: "", limitGiB: null, hardLimit: null, volumeId: "",
  mounts: [], ports: [], env: [], sshUser: "",
});

/** The form's GPU part as the container has it; cards the site no longer offers are chosen anew. */
export function startDefaults(container: ComputeContainer, offers: ComputeContainerOffer[]): CreateValues {
  const { gpu } = container;
  const offered = offers.some((offer) => offerKey(offer) === offerKey(gpu));
  return { ...createDefaults(container.image), name: container.name, model: offered ? offerKey(gpu) : "", privileged: container.privileged, count: gpu.count, volumeMode: "none" };
}

export const isNewVolume = (mode: CreateValues["volumeMode"]) => mode === "new" || mode === "own";

type Need = (path: keyof CreateValues, message: string) => void;

const schemaOf = (check: (values: CreateValues, need: Need) => void) =>
  z.custom<CreateValues>().superRefine((values, ctx) => check(values, (path, message) => ctx.addIssue({ code: "custom", path: [path], message })));

const needModel = (t: TFunction<"computeContainers">, values: CreateValues, need: Need) => {
  if (!values.privileged && values.count !== 0 && !values.model) need("model", t("create.modelRequired"));
};

export const moveSchema = (t: TFunction<"computeContainers">) => schemaOf((values, need) => needModel(t, values, need));

/**
 * Only what the form cannot be sent without; every rule about the values is the
 * server's. A user with keys says which of them open the container.
 */
export function createSchema(t: TFunction<"computeContainers">, hasKeys: boolean) {
  return schemaOf((values, need) => {
    if (!values.name.trim()) need("name", t("create.nameRequired"));
    if (!values.image.trim()) need("image", t("create.imageRequired"));
    if (hasKeys && values.sshKeyIds.length === 0) need("sshKeyIds", t("keys.required"));
    needModel(t, values, need);
    if (isNewVolume(values.volumeMode) && !values.storageId) need("storageId", t("create.storageRequired"));
    if (values.volumeMode === "existing" && !values.volumeId) need("volumeId", t("create.volumeRequired"));
  });
}

function gpuRequest(values: CreateValues, offers: ComputeContainerOffer[]): ComputeContainerCreateRequest["gpu"] {
  const offer = offers.find((item) => offerKey(item) === values.model);
  if (values.privileged) return { vendor: offer?.vendor, model: offer?.model, ...(values.node ? { node_uuid: values.node } : {}) };
  if (values.count === 0) return { count: 0 };
  const indexes = values.node ? values.gpuIndexes.map(Number) : [];
  return {
    vendor: offer?.vendor,
    model: offer?.model,
    count: indexes.length || (values.count ?? 1),
    ...(values.node ? { node_uuid: values.node } : {}),
    ...(indexes.length ? { gpu_indexes: indexes } : {}),
  };
}

/** A command left as the image has it is the image's own program, run without a shell around it. */
function launchRequest({ launch, command, imageCommand }: CreateValues): Pick<ComputeContainerCreateRequest, "run_program" | "entrypoint"> {
  // Said outright: left out, an official image runs its own.
  if (launch === "none") return { run_program: false };
  const line = command.trim();
  return line === "" || line === imageCommand ? { run_program: true } : { entrypoint: ["/bin/sh", "-c", line] };
}

function sizeRequest({ privileged, cpuCores, memoryGiB }: CreateValues): ComputeContainerCreateRequest["size"] {
  if (privileged) return undefined;
  if (cpuCores === null && memoryGiB === null) return undefined;
  return {
    ...(cpuCores === null ? {} : { cpu_millis: Math.round(cpuCores * 1000) }),
    ...(memoryGiB === null ? {} : { memory_bytes: Math.round(memoryGiB * GIB) }),
  };
}

/** Names the size also when it is left empty: that is the site's own, not the one the container had. */
export const startRequest = (values: CreateValues, offers: ComputeContainerOffer[]): ComputeContainerStartRequest =>
  ({ gpu: gpuRequest(values, offers), ...(values.privileged ? {} : { size: sizeRequest(values) ?? {} }) });

/** What a move may choose from: the offers without the node the container is on. */
export const elsewhere = (items: ComputeContainerOffer[], node: string): ComputeContainerOffer[] =>
  items.map((offer) => ({ ...offer, nodes: offer.nodes.filter((item) => item.uuid !== node) }));

/** An empty name lets the server number the old one. */
export const moveRequest = (values: CreateValues, offers: ComputeContainerOffer[]): ComputeContainerMoveRequest =>
  ({ ...startRequest(values, offers), ...(values.name.trim() ? { name: values.name.trim() } : {}) });

/** The data volume and the mounts of the request, as far as they are chosen. */
export function filesRequest(values: Pick<CreateValues, "volumeMode" | "volumeName" | "storageId" | "limitGiB" | "hardLimit" | "volumeId" | "mounts">): Pick<ComputeContainerCreateRequest, "volume" | "mounts"> {
  const volume: ComputeContainerCreateRequest["volume"] = values.volumeMode === "existing" && values.volumeId
    ? { id: values.volumeId }
    : isNewVolume(values.volumeMode) && values.storageId
      // An empty name lets the server take the container's.
      ? { name: values.volumeName.trim(), storage_id: Number(values.storageId), ...limitRequest(values) }
      : undefined;
  const mounts = values.mounts.map((mount) => {
    const [kind, id] = mount.split(":");
    return { kind: kind as "model" | "shared", id: Number(id) };
  });
  return { ...(volume ? { volume } : {}), ...(mounts.length ? { mounts } : {}) };
}

export function createRequest(values: CreateValues, site: Pick<ComputeContainerOffers, "items" | "images" | "privileged">): ComputeContainerCreateRequest {
  const ports = values.ports.filter((port) => port.port !== null).map(portRequest);
  const env = Object.fromEntries(values.env.filter((item) => item.name.trim()).map((item) => [item.name.trim(), item.value]));
  const size = sizeRequest(values);
  return {
    name: values.name.trim(),
    image: values.image.trim(),
    ...launchRequest(values),
    ...(values.webPassword && officialImage(site.images, values.image)?.web_port ? { web_password: values.webPassword } : {}),
    ...(values.privileged ? { privileged: true } : {}),
    gpu: gpuRequest(values, values.privileged ? site.privileged?.items ?? [] : site.items),
    ...(size ? { size } : {}),
    ...filesRequest(values),
    ...(ports.length ? { ports } : {}),
    ...(Object.keys(env).length ? { env } : {}),
    ...(values.sshKeyIds.length ? { ssh_key_ids: values.sshKeyIds.map(Number) } : {}),
    ...(values.sshUser.trim() ? { ssh_user: values.sshUser.trim() } : {}),
  };
}
