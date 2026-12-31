# ADR 0174: The core runs sets of whole-machine compute containers; a compiled module decides what a set is and who gets one

Date: 2026-12-30 · Status: Accepted (product owner, 2026-12-30)

## Background

Some programs need several whole machines at once: one container on each, able to talk to each other directly, and either all of them or none. The existing compute containers ([ADR 0173](0173-native-compute-containers.md)) cannot be combined into that. Claiming one machine at a time lets two people hold half each and wait for the other half. The containers sit on their own bridges and cannot reach each other. When one starts while another still pulls its image, the program on the first one times out.

What such a set is called, who may have one, how many machines, and how machines are picked differ widely between sites. Claiming, starting and isolating them has no second right way, and needs the core's ledger and the program on the node.

## Decisions

1. **The core runs "a set of compute containers", for compiled modules to use.** The core has no page, API or route of its own that makes one. Without such a module nothing changes. A module gets `computecontainer.Sets` from `Host.ComputeContainerSets()`: look at the machines, create, start, claim, stop, restart, keep, delete, replace a member, read the members. The module keeps what the set is called, which project it belongs to and how many machines of which kind it wants. The core keeps none of that and does not interpret the set's ID.
2. **Every member is a compute container.** Membership is a few columns on `compute_containers` (set, module, position, address, whether it uses RDMA) and one table with the environment the module gives. The web terminal, SSH, ports, logs, saving an image and card time apply to a member as they are, not in a second copy. Actions that make sense only for all of them (start, stop, restart, delete, keep, move) are not offered on a member; they go through the module, for the whole set.
3. **Each member has a machine to itself, and the set claims all at once.** All machines are claimed in one transaction, and when one is missing none is claimed. In the queue the set holds one place, and the machines chosen for it are not given to later requests, so small requests do not keep overtaking a large set. A set that is not complete by the deadline stops waiting. The module chooses the machines; the core checks that each one is usable and checks again in the transaction.
4. **The members start together once all are ready.** The state `prepared` means that the image is on the node, the data volume is mounted and only the start is missing. The node reports that and waits. When the last member is ready, the server tells all of them to start. Stop and restart are for all members too, and an idle stop needs all of them to be idle.
5. **Members use the machine's own network, with no added privilege.** A NIC of several hundred Gbit/s, or RDMA, loses most of its speed behind a bridge and address translation. The container runs on the host network, RDMA devices are granted as a typed grant, and it gets neither `NET_ADMIN` nor `NET_RAW`. Addresses and environment come from the networks already loaded on the nodes, by the rules of a multi-node deployment (`planning.NodeGroups`). There is no new network configuration and no automatic speed test.
6. **Isolation is on the sending side, by cgroup.** A container on the host network has no address of its own; only the sender of a packet can be told. The node gives the container's cgroup a chain of its own in `OUTPUT`: it lets the set's members through, and refuses all addresses of machines with other sets, the networks the site denies and the cloud metadata address. Ordinary compute containers cannot reach machines with a set either. This needs cgroup v2. Where it cannot be done the container is shown as not isolated, and still runs. See the limits below.
7. **Members log in to each other with a key that belongs to the set alone.** The key is derived from the master key and the set's ID and is not stored. The SSH server in the container listens on the members' address as well and accepts only this key there. Users still come only through the gateway, so disabling an account takes effect at once. Members know each other by names such as `node-0` and `node-1`, and the platform writes their host keys, so nobody has to confirm one.
8. **A data volume on shared storage is one for all members; on other storage each machine has its own.** A shared one can only be a directory, because a disk image is attached to one machine at a time (ADR 0173, decision 17). When a member is replaced, the shared volume stays with the set, the old machine's own volume stays where it is, and the new member gets a new one.
9. **The platform does nothing by itself when a machine goes offline.** The other members keep running and keep their GPUs. Whether to wait or to take another machine is the user's decision, through the module: the platform does not know whether the program can go on.
10. **Without the module, members can still be seen and stopped.** The core's list normally leaves members out, so that they do not show twice. In a build without the module that made them they are back in the core's list and can be stopped, restarted and deleted; otherwise the machines would stay taken.

## Rejected alternatives

- **The whole feature in the core.** Names, a catalog of machine types, quotas and the rules for picking machines change from site to site, and each would become a setting.
- **The module creates compute containers one by one.** That cannot be all or nothing, and queued sets would block each other.
- **An overlay network for each set.** It costs much of the speed, rules out RDMA and adds a network to operate.
- **Each member waits for the others.** The image would need something added, and the program's own timeout already runs.
- **Blocking on the receiving side.** The receiver cannot tell which container sent a packet. Blocking a machine's address would also stop inference and model transfers between nodes.

## Limits

- Only ordinary TCP and UDP are blocked. RDMA does not pass the kernel's firewall; a site that needs that separated does it on the switch.
- Whoever can reach the machine can reach the ports a member listens on. Services need a password of their own.
- A privileged member is root on the node and can change these rules.
- The isolation is meant for the same case as in ADR 0173: one organisation whose people trust each other but make mistakes.

## Extension level

L2 by [ADR 0084](0084-extension-levels-and-table-kind-registry.md): compiled modules call it through `Host`; plugin packages cannot. Against the criteria of decision 3:

- It has one definition, `computecontainer.Sets`. The core names no module and does not ask whether one is available.
- It is not on a hot path. Each call is one action of a user or one throttled claim on the leader, and no hook runs per request, so it needs no pushed table. Decision 6 asks to consider a table kind first. These are actions (taking machines, starting, stopping), not judgements that can be compiled into a snapshot beforehand, and a table cannot express their results and failures.
- It loosens no restriction. The machines a module chooses still pass the core's checks and claim, privilege is still subject to all conditions of [ADR 0129](0129-container-host-access-refused-by-default.md), and a caller sees and changes only members it has a right to.
- The caller bounds the range ([ADR 0094](0094-tenant-as-ownership-scope.md), decision 9). Members are returned as far as the caller reaches, writes go through the caller's tenant, and every member has an audit event of its own whose action belongs to the module.
- It is not open to plugin packages. It decides what runs on a node and which devices it gets, which goes beyond what ADR 0071 gives them.

<!-- translation-source-sha256: db431c629e345d587824ea08ce6d0e931dcad8864b7149fb0f3282a981f0e2bf # ADR 0174: The core runs sets of whole-machine compute containers; a compiled module decides what a set is and who gets one -->

<!-- translation-source-sha256: f96be468250228b6667a1396ac1955751308cd2d06c1b0c03d5ff104890546eb ## Background -->

<!-- translation-source-sha256: 3929de1a5b5b95c966478937edf02cdd9b612f170682044f15b7a8306d75cbb1 ## Decisions -->

<!-- translation-source-sha256: 66c44628c079d1cebfe6cf7828daa16ea395798989042c108177618be5710fdb ## Rejected alternatives -->

<!-- translation-source-sha256: 7a3d08c85cd633331d9ea127e79f6cb688fd13aaef00f337b75681152b5dd1bc ## Limits -->

<!-- translation-source-sha256: b4a87519714b96b343cb9b161b4434ce4fbe07f8ff28134cf031c2999c260919 ## Extension level -->
