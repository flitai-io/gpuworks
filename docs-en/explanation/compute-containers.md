# Compute Containers

A compute container is a long-lived development environment: choose an image and GPUs, create it once, then stop and start it at any time and keep the files. It differs from a deployment, whose instances the platform creates again whenever it needs to; a compute container is never created again. For the design decisions see [ADR 0173](../adr/0173-native-compute-containers.md), for the interface the [REST API](../reference/api.md).

## Three Objects

| Object | What it holds | When it goes away |
|---|---|---|
| Container | The system disk: installed software, changed files | Its owner or an administrator deletes it |
| Data volume | The directory mounted at `/workspace`, with an optional size limit | Deleted on its own, into the trash first; refused while a container uses it |
| Saved image | The system disk at one moment | A platform administrator deletes it in the image catalog |

Deleting a container deletes neither its data volume nor its saved images. The next container can use the same data volume.

When a container is lost (for example, someone removed it by hand on the node), the platform says so and never puts an empty one in its place.

## The Trash of Data Volumes

When a data volume is deleted, its node renames the directory into the trash of the same storage. From then on nothing can mount it. Every file is kept, and still takes disk space.

- It is kept for 72 hours by default and then deleted for good. An administrator can change the time; with 0, deleting a volume deletes it for good. A change applies to volumes deleted afterwards; those already in the trash keep their time.
- Until then its owner and administrators can restore it, or delete it for good at once.
- A volume in the trash does not hold its name. If the name was taken meanwhile, restore it under another.
- While its node is offline, moving and erasing wait until it is connected again.

## What an Image Needs

A container runs its image's own command, or one given when it is created. When that command ends, the container stops. Images whose default command is a shell or the Python interpreter, such as `ubuntu` and `pytorch/pytorch`, keep running on docker nodes. nerdctl nodes cannot do this: give a command that does not end, such as `sleep infinity`.

## Starting and Stopping

A stop always releases the GPUs; the files stay on the node. On the next start:

1. The container gets its former GPUs back if they are free.
2. If they are taken and the same node has other free ones, the platform commits the system disk to an image local to the node and creates the container again with the new GPUs. The files are the same; the start takes longer.
3. If none are free, the start waits or fails, as the request says.

The container runtime keeps the directories an image declares with `VOLUME` in volumes of their own. When the cards change, the platform mounts those volumes in the new container; deleting the container deletes them. A saved image does not include them.

## Queue and Quota

There is one queue per vendor and model, first come first served. When GPUs come free, the earliest request gets them; a request for several GPUs gathers them on one node only and does not hold back the free GPUs of the whole cluster. A wait longer than the limit (24 hours by default) ends.

By default an account holds at most 4 GPUs and has at most 5 containers. Administrators can change the default and give an account a quota of its own.

A GPU has one holder at a time: no inference instance is placed on a GPU a compute container holds, and no compute container gets a GPU an inference instance uses.

## CPU and Memory

Each GPU brings a fixed share of the node's CPU and memory: (total − system reserve) ÷ number of GPUs. A container without GPUs has a fixed size (2 cores and 8 GiB by default). Going over the memory limit affects that container only.

## Idle Stop

By default a container that is idle for 8 hours in a row is stopped and its GPUs released; the console warns 30 minutes before. Idle means that every GPU is below 5% utilization and the CPU use is below one core. An open terminal or editor does not count as use.

The owner can put the stop off, by at most 72 hours at a time. While monitoring data is missing, a container does not count as idle and is not stopped.

## Which Nodes

No node is open by default; an administrator opens all of them, those with a label, or chosen ones. A node needs Linux, an agent that runs as root, and docker or nerdctl. Slurm hands out the GPUs of a Slurm cluster's nodes, so those run no compute containers.

A node with compute containers or local data volumes on it cannot be deleted; delete those first. When a node is offline for good, a platform administrator can force its deletion: its containers are marked lost, and its local data volumes are gone.

## Permissions

- An ordinary account sees only its own containers and data volumes.
- A tenant administrator for the tenant's containers, and a platform administrator for all of them, have every right of the owner: view, start, stop, log in, save, delete.
- A saved image holds all of its user's files. Only that user and the administrators above can see it and create containers from it, and it cannot be deployed.
- Every change is recorded as an audit event, including what an administrator does to somebody else's container.

## Isolation

Containers are on a bridge of their own. They cannot reach each other, the node itself, the cloud metadata address, or the networks an administrator denies. The platform names the subnet of the bridge and does not leave it to Docker, which takes one of 172.16.0.0/12 and can cut a node off from a site that uses those addresses: a node takes the first `/22` of `container_network` (`100.96.0.0/16` by default) that overlaps none of its routes, and refuses to start the container, saying why, when there is none. When the rules cannot be put in place, the container is marked as not isolated.

Containers share the node's kernel. This isolation suits people of one organization who trust each other; it is not a security boundary against strangers.

<!-- translation-source-sha256: 3026c63d7397636a0086b2e978f6de2617f5cbfcd6ea9042dca9275ae1180939 # Compute Containers -->

<!-- translation-source-sha256: 7ec31e17d6c51241b407ebcd83b5be8d827f0359ae364ac62d5c244db15f6401 ## Three Objects -->

<!-- translation-source-sha256: b2d061a425da23fda6541b8d30ad97558093c9908e5785ee84d10e9f5fc92e90 ## The Trash of Data Volumes -->

<!-- translation-source-sha256: 199bb184fe7011e36ec2ac7613f3e496c5db00ad5fba96aff7f989c7820969bd ## What an Image Needs -->

<!-- translation-source-sha256: 5344040bc69fff5b1eee2b255cde688eacfcbe51cfe9dad13ab4b5456538351f ## Starting and Stopping -->

<!-- translation-source-sha256: 744fdc4f40cd2c791ab72805412a550ea8a8cd6ce57c41566b8f11f1437f98e7 ## Queue and Quota -->

<!-- translation-source-sha256: 30c629ae530050aa29362a6853742bb83551c6c7c2979ec53e5c619c922babe8 ## CPU and Memory -->

<!-- translation-source-sha256: 2a4268b4de32124d891080f73c69e35b27cc43be9d2a5a5957281ccf568a53fa ## Idle Stop -->

<!-- translation-source-sha256: be555e07559f950bd5dbfc4fce371ac8fa2ad49863b77ece8afba1a9c8a8f42b ## Which Nodes -->

<!-- translation-source-sha256: b17bfb9234ec64be09d93c1753ac09279826dcca60604addde0f05666e3a064e ## Permissions -->

<!-- translation-source-sha256: 68161878e4fd0de44302a81903c1b276f905e59a916d6be193acc904fda19341 ## Isolation -->
