# Compute Containers

A compute container is a long-lived development environment: choose an image and GPUs, create it once, then stop and start it at any time and keep the files. It differs from a deployment, whose instances the platform creates again whenever it needs to; a compute container is never created again. For the design decisions see [ADR 0173](../adr/0173-native-compute-containers.md), for the interface the [REST API](../reference/api.md), and for how to create one and connect to it [Use Compute Containers](../how-to/use-compute-containers.md).

## Three Objects

| Object | What it holds | When it goes away |
|---|---|---|
| Container | The system disk: installed software, changed files | Its owner or an administrator deletes it |
| Data volume | The files mounted at `/workspace`, with an optional size limit | Deleted on its own, into the trash first; refused while a container uses it |
| Saved image | The system disk at one moment | Its owner or an administrator deletes it; refused while a container was made from it |

Deleting a container deletes neither its data volume nor its saved images. The next container can use the same data volume.

When a container is lost (for example, someone removed it by hand on the node), the platform says so and never puts an empty one in its place.

## The Size Limit of a Data Volume

How a data volume keeps to its limit is decided when it is created and cannot be changed later:

| | Refuse writes past the limit (default) | Only count usage |
|---|---|---|
| How | The files are in a disk image of a fixed size, which the node mounts when the container starts | The files are in a directory of the storage |
| When full | Writes fail with "no space left on device", and nobody else is affected | Writes still succeed, except on XFS with project quotas, which refuses them too |
| Storages | Any, NFS included | Any |
| Changing the size | Grows while the container runs, never shrinks | Up or down; 0 is no limit |

An administrator can change the default, and users can choose for each volume they create. A data volume without a limit only counts its usage.

A disk image does not reserve its space: it takes what is written to it and gives back what is deleted. The limits of all data volumes together can therefore exceed the storage. When the storage itself is full, a volume being written to becomes read-only even below its limit, and what was written last and had not reached the disk is lost; until the storage has free space again, a container that was stopped cannot start. Files that had reached the disk are not affected: free some space and start the container again to go on using them.

To keep it from coming to that, once the free space of a storage on a node is below the **disk reserve** (a storage setting; by default 10% of the disk, at most 50 GiB):

- no data volume can be created on this storage or grown;
- no container that uses one can start, and those in the queue go on waiting; a move also needs room on the target node for the copy of the data volume;
- the overview's "Needs attention" and the storage page tell administrators.

Running containers are not affected and go on writing. Nodes report their free space once a minute, so fast writes can still fill the storage: keep the reserve large enough. When space is short, delete data volumes you do not need (those in the trash take space too, until they are deleted for good), or have an administrator clean up the storage. When a container has to start so that files in it can be removed, an administrator can lower the reserve for the time being.

Mounting one disk image on two nodes at once would damage its files. A node that mounts one therefore writes `disk.img.holder` beside it and removes that file after the container is stopped or deleted; any other node that finds it refuses to mount the image. The file stays behind when a node breaks down for good. Once you are sure that machine no longer uses the volume, delete the file at the path the error names, then start the container.

## The Trash of Data Volumes

When a data volume is deleted, its node renames the directory into the trash of the same storage. From then on nothing can mount it. Every file is kept, and still takes disk space.

- It is kept for 72 hours by default and then deleted for good. An administrator can change the time; with 0, deleting a volume deletes it for good. A change applies to volumes deleted afterwards; those already in the trash keep their time.
- Until then its owner and administrators can restore it, or delete it for good at once.
- A volume in the trash does not hold its name. If the name was taken meanwhile, restore it under another.
- While its node is offline, moving and erasing wait until it is connected again.

## How Many of Each

By default one person keeps at most 10 data volumes, those in the trash included, and 10 saved images. An administrator can change this; 0 is no limit. At the limit no more can be made; those that exist stay.

## What an Image Needs

Enter any image reference, or choose an official image:

| Official image | What is in it | Web interface |
|---|---|---|
| SSH | Ubuntu 24.04, everyday tools, Python 3 | none |
| VS Code | the same plus VS Code in the browser (code-server) | 8080 |
| Linux desktop | the SSH image plus an XFCE desktop in the browser (KasmVNC), Firefox and Chinese fonts | 6901 |
| PyTorch + JupyterLab | the SSH image plus PyTorch and JupyterLab; NVIDIA cards only | 8888 |

The official images are for x86 only so far. They are on both Docker Hub and Huawei Cloud SWR, and a node pulls from the one it reaches faster.

The web interface of an official image asks for the password set when the container was created; the desktop takes any user name with it. Without a password it does not start, because an HTTP port may be open to everybody; SSH and the web terminal are not affected. The caches of pip, conda, Hugging Face and ModelScope are in `/workspace` by default, which keeps the system disk small.

In a container with an NVIDIA card, the card draws the OpenGL programs of the desktop; without one, or with a card of another vendor, the CPU does. The CPU draws the windows of Vulkan programs.

Any Linux image works. It needs neither sshd nor a command that keeps running.

The first process of a container is the platform's own program, which the node mounts read-only. It does three things:

- It runs an SSH server that listens only on `127.0.0.1:39022` in the container; the SSH entry forwards to it. An sshd of the image can use port 22 as usual.
- At every start it runs what was chosen when the container was created: the image's own start command, one the user wrote, or nothing. When the program ends, the container does not stop, and the platform shows the exit code.
- When the container stops, it tells the program first and then ends the other processes.

A saved image does not contain this program and has the original image's command.

## Starting and Stopping

A stop always releases the GPUs; the files stay on the node. On the next start:

1. The container gets its former GPUs back if they are free.
2. If they are taken and the same node has other free ones, the platform commits the system disk to an image local to the node and creates the container again with the new GPUs. The files are the same; the start takes longer.
3. If none are free, the start waits or fails, as the request says.

The container runtime keeps the directories an image declares with `VOLUME` in volumes of their own. When the cards change, the platform mounts those volumes in the new container; deleting the container deletes them. A saved image does not include them.

## Moving to Another Machine

Once created, a container starts only on its node. A move makes a container like it on another machine and copies the files there:

1. The system disk is saved as an image, which is sent to the target node.
2. A data volume on local storage is copied as a whole into a new one. The copy counts only when both sides have the same number of files and bytes. A data volume on shared storage is not copied; it goes over to the new container.
3. When all files are there, the new container claims its GPUs and starts, or waits in the queue.

The nodes send to each other directly. Where they cannot connect, the server relays, as far as the site allows it. After a node was away or the server restarted, the platform goes on by itself, copying a data volume from the beginning. The old container and its local data volume stay until their owner deletes them, so a failure loses no files; until then they take the space twice.

The directories an image declares with `VOLUME` are not on the system disk and do not move.

## Queue and Quota

There is one queue per vendor and model, first come first served. When GPUs come free, the earliest request gets them; a request for several GPUs gathers them on one node only and does not hold back the free GPUs of the whole cluster. A wait longer than the limit (24 hours by default) ends.

By default an account holds at most 4 GPUs and has at most 5 containers. Administrators can change the default and give an account a quota of its own. Several requests of one person can wait at once, but the free cards kept for them stay within that person's quota. A disabled account's requests are given no more cards.

A GPU has one holder at a time: no inference instance is placed on a GPU a compute container holds, and no compute container gets a GPU an inference instance uses. Inference goes first: the GPUs of a replica that crashed are kept 5 minutes for its deployment to launch it again before a waiting container gets them, unless the deployment is stopped.

## CPU and Memory

CPU and memory go by the GPUs, not by the node, so the same request is the same size on every machine: each GPU brings 8 cores and as much memory as it has of its own, but at least 32 GiB. A container without GPUs gets 2 cores and 8 GiB. When creating or starting one you can ask for another CPU and memory, up to twice the default. Administrators set these defaults and the factor.

- **Memory is never oversold.** A node first keeps the system reserve (10% by default) and gives the rest to containers, those without GPUs included; when too little is left, a request goes to another node or waits. Memory used by inference instances is not counted: raise the reserve where both share a machine.
- **CPU can be shared.** Where a machine has too few cores, a container's limit is all the cores the node can give, and containers slow each other down when all are busy.
- **A machine with little memory may not have enough for all its GPUs.** Eight 80 GiB GPUs need 640 GiB by default, so a 512 GiB machine has room for 5. The console says so when you create a container; ask for less memory, or have an administrator lower the ratio.

Going over the memory limit affects that container only.

## Idle Stop

By default a container that is idle for 8 hours in a row is stopped and its GPUs released; the console warns 30 minutes before. Idle means that every GPU is below 5% utilization and the CPU use is below one core. An open terminal or editor does not count as use.

The owner can put the stop off, by at most 72 hours at a time. While monitoring data is missing, a container does not count as idle and is not stopped.

## Which Nodes

No node is open by default; an administrator opens all of them, those with a label, or chosen ones. A node needs Linux, an agent that runs as root, and docker or nerdctl. Slurm hands out the GPUs of a Slurm cluster's nodes, so those run no compute containers.

A node with compute containers or local data volumes on it cannot be deleted; delete those first. When a node is offline for good, a platform administrator can force its deletion: its containers are marked lost, and its local data volumes are gone.

## Permissions

- An ordinary account sees only its own containers and data volumes.
- A tenant administrator for the tenant's containers, and a platform administrator for all of them, have every right of the owner: view, start, stop, log in, save, delete.
- A saved image holds all of its user's files. Only that user and the administrators above can see it and create containers from it, and it cannot be deployed. The copy pushed to a registry is protected by that registry's own permissions.
- Every change is recorded as an audit event, including what an administrator does to somebody else's container.

## Privileged Containers

A privileged container can run Docker and mount file systems. Whoever signs in to it is root on the node: they can read and write every file on it, and may get around the network isolation below and the size limit of a data volume. So none can be created by default. All of these have to hold:

- `server.yaml` has `allow_container_host_access: true`, and **Allow containers to access the host** is on in the security settings.
- The node is among the **Allowed nodes** under **Settings → Compute containers → Privileged containers**. That list and the nodes open to ordinary containers do not affect each other.
- Whoever creates it is a platform administrator. Ordinary accounts and tenant administrators cannot.

Each privileged container has a machine to itself: it takes every GPU and all the memory the node gives out, and no other compute container or inference instance may be on it. All the GPUs of the machine count toward the owner's **limit of GPUs per person** (4 by default): without that much left, it can neither be created nor started. For a machine with 8 GPUs, raise the limit to at least 8 first; the **Accounts** page raises it for one person only. When the node is chosen automatically, machines within the limit come first. A stopped one no longer counts. Whether a container is privileged is settled when it is created and cannot be changed.

When the security setting is turned off, running privileged containers go on, but a stopped one does not start again, and none can be restarted or moved. An owner who is no longer a platform administrator can only stop and delete it.

## Isolation

Containers are on a bridge of their own. They cannot reach each other, the node itself or the cloud metadata address. When the server runs on the same machine, its own ports are the exception. An administrator chooses what else they reach:

- **Open** (the default): everything but the networks the administrator denies.
- **Internet only**: no internal address either (`10.0.0.0/8`, `100.64.0.0/10`, `172.16.0.0/12`, `192.168.0.0/16`).
- **Allowlist only**: nothing but the networks on the allowlist.

The allowlist applies in every mode. The node's DNS servers always resolve names. iptables on the node enforces the rules, for every protocol; a change reaches running containers within 15 seconds.

A platform administrator can give one container a setting of its own in its details. It replaces the site's rules, including the networks the site denies. It takes effect within seconds, without a restart; for a second or two after a start the site's rules still hold. Users see the setting of their container and cannot change it.

The platform names the subnet of the bridge and does not leave it to Docker, which takes one of 172.16.0.0/12 and can cut a node off from a site that uses those addresses: a node takes the first `/22` of `container_network` (`100.96.0.0/16` by default) that overlaps none of its routes, and refuses to start the container, saying why, when there is none. When the rules cannot be put in place, the container is marked as not isolated.

Containers share the node's kernel, and a privileged container has none of this isolation. This isolation suits people of one organization who trust each other; it is not a security boundary against strangers.

<!-- translation-source-sha256: 4fa4971bcd8cbe4ea9fc76a3dfcefdfb1f679ae40be9fed5d6f97433142f0e50 # Compute Containers -->

<!-- translation-source-sha256: b1654fabc304ff651bb0df9c82d01741593ab3c356851dedd6f30bddf91adb92 ## Three Objects -->

<!-- translation-source-sha256: 1ed3fb4fbf99de521793abe5a6d17fe9a7bce34ad6cc65f8cb7cbbc3aec6ecb4 ## The Size Limit of a Data Volume -->

<!-- translation-source-sha256: b2d061a425da23fda6541b8d30ad97558093c9908e5785ee84d10e9f5fc92e90 ## The Trash of Data Volumes -->

<!-- translation-source-sha256: 2af0ac254fbca97d8ce9317f34f68f6b09e73bfeec984227e6a6d940f75c688a ## How Many of Each -->

<!-- translation-source-sha256: 4bc5da06b505c378e9ceb39c45d88bd2056047ea3f7950551fa0a56e664d996e ## What an Image Needs -->

<!-- translation-source-sha256: 5344040bc69fff5b1eee2b255cde688eacfcbe51cfe9dad13ab4b5456538351f ## Starting and Stopping -->

<!-- translation-source-sha256: 4d222c4fd0b0306f4a188d01b095708c90be168a15b322ed9abe360d87d17ca6 ## Moving to Another Machine -->

<!-- translation-source-sha256: a23b088cacbad7bbb90df88bb258165f4c8f9d66c378d577964eb6abddba3947 ## Queue and Quota -->

<!-- translation-source-sha256: 2f71c06e012c19c7ca76789427f642b5de500d6b4c4114ddf5e64df15aa1d1d8 ## CPU and Memory -->

<!-- translation-source-sha256: 2a4268b4de32124d891080f73c69e35b27cc43be9d2a5a5957281ccf568a53fa ## Idle Stop -->

<!-- translation-source-sha256: be555e07559f950bd5dbfc4fce371ac8fa2ad49863b77ece8afba1a9c8a8f42b ## Which Nodes -->

<!-- translation-source-sha256: 13f820c44c261ec734707e27b15c4194adace5d1f2066c0dd2ed863a2644b442 ## Permissions -->

<!-- translation-source-sha256: ed30eb950f7d3db6657985aa83116220936708923e992dbdf5c3494b1f224590 ## Privileged Containers -->

<!-- translation-source-sha256: 48143eae016aafc83a71dd4eaf75ad2803ded872946f34fb8447e1f643fc9bf1 ## Isolation -->
