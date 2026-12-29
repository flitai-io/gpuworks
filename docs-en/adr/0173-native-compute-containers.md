# ADR 0173: Compute containers are a native platform feature; SSH goes through one gateway; container ports are dialed inside the network namespace

Date: 2026-12-26 · Status: Accepted (product owner, 2026-12-26), being implemented

## Background

Engineers in an organization need a long-lived GPU development environment: they pick the image, their files are still there after a stop and a start, and they reach it with a browser terminal, plain `ssh` or VS Code. The platform's inference instances are driven by deployments and rebuild their container on every start, so they cannot serve this purpose.

The earlier plan made it an installable application on top of mechanisms the platform provides. Practice showed that the hard parts are all in the platform: claiming cards, quotas, storage, connections and tenants. Splitting it into an application did not reduce the platform's code; it added a layer of authorization and forwarding.

The users are mainly inside one organization. Rental platforms rely on price to make people shut machines down; inside an organization that pressure is missing, so quotas, queueing and idle reclaim are basic features.

## Decision

1. **Compute containers are a native feature.** The interface calls them "compute containers"; code and API use `compute_container`. There are three objects with independent lifetimes: the container, the data volume (`/workspace`) and the saved image. Deleting a container deletes neither of the other two.
2. **A container is created once and then only started and stopped.** The writable layer is the user's files. A stop always releases the cards. The next start prefers the original cards; when the cards change, the writable layer is committed to a node-local image and the container is created again with the new cards. The platform never recreates a lost container and never deletes a compute container that the desired state does not name.
3. **There is one ledger of cards.** A partial unique index on node and card number in the table `card_claims` guarantees one holder per card. Inference placement, the fleet card view and compute container claims all read it; creating an inference instance refuses a held card in the same transaction.
4. **One scheduler, two entrances.** "Model × count" is the default; naming a node or cards only adds a condition. The service filters and orders the candidate nodes, and the store checks the quota and claims in one transaction. The queue is first come, first served per card model; a waiter accumulates cards on one candidate node only, and other nodes stay open to later requests.
5. **Nodes are not open by default.** An administrator opens all of them, those with a label, or single ones. Only an agent running as root with docker or nerdctl is supported.
6. **Every container has CPU, memory and process limits.** Each card brings (node total − system reserve) ÷ number of cards.
7. **SSH goes through one gateway, as a jump host.** `ssh -J gw@<server>:2222 <user>@<container ID>`. The gateway authenticates with the public keys accounts registered, only forwards to port 22 of containers the account may access, and gives no shell. The user's SSH session ends in the container's own sshd, so the gateway cannot see its content. A public key need not be globally unique (ADR 0094): access is granted when any account that registered it may access the container.
8. **Ports are dialed inside the container's network namespace.** The agent enters it and connects to `127.0.0.1:<port>`. Nothing is published on the node, ports can be added while the container runs, and services listening only on loopback are reachable.
9. **An HTTP port is public or private to its owner, public by default.** The platform does not authenticate a public port; an administrator can turn public ports off for the whole site. User content is never served on the console's origin: with a wildcard domain each port has its own subdomain, otherwise a port pool is used.
10. **Containers are on their own bridge and cannot reach each other.** With two iptables chains of its own, the agent keeps containers from the node, the cloud metadata address and the networks the site denies, lets nothing through over IPv6 (link-local addresses), and changes no other rule. The bridge takes its subnet from a range the site sets, clear of the routes the node has; the runtime never picks it. When the rules cannot be installed, that is shown as it is and not treated as isolated.
11. **Login data is mounted from a read-only directory, not passed in environment variables.** Environment variables would enter a committed image and cannot change while the container runs.
12. **Idle reclaim is on by default.** A container whose GPUs and CPU are idle for 8 hours is stopped, with a notice 30 minutes earlier, and the user can extend it. An open SSH or web connection does not count as use.
13. **Administrators have every right of a container's owner.** A site administrator may start, stop, log in to and delete every container, a tenant administrator those of the tenant. The container's own sshd has to know them, so the public keys given to a container are its owner's and the administrators'; whether a login is allowed is decided by the gateway at each connection, by the rights held at that moment. Entering a container (a web terminal, SSH, a port opened from the console) is audited as an action of its own, `compute_containers.connect`, apart from starting and stopping; so is entering somebody else's.
14. **A deleted data volume goes to the trash first.** The node renames its directory into `.gpuworks/volumes-trash` of the same storage: nothing can mount it and its files are unchanged. It is erased at `purge_at`, 72 hours later by default; an administrator can change that, and 0 erases at once. The time is fixed and stored when the volume is deleted, so a later change of the policy never erases early what was promised to be kept. Only the server decides when to erase, which is why this is not `.gpuworks/trash`, which nodes sweep by age. A node is given a volume's ID and never a path; it refuses a path through a symbolic link, a directory with a mount inside, and a volume a container has, and it erases files only inside the trash.

## Rejected approaches

- **An installable application.** See the background.
- **One SSH port per container.** The port pool is finite, firewalls must open ranges, and the platform could not cut connections when an account is disabled.
- **A gateway that terminates SSH.** It would see the session's content and would have to reimplement sftp, port forwarding and ptys.
- **Publishing ports on the node.** They are fixed when the container is created; adding one would mean a new container.
- **A shared bridge whose containers reach each other.** One person's service without a password would be open to everyone on the machine.

## Limits

Isolation is designed for one organization whose members trust each other but make mistakes. Ordinary containers share the kernel with the host, and no promise is made to stop a malicious user from escaping. To rent capacity to outsiders, use virtual machines as nodes.

## Extension level

L1 configuration under [ADR 0084](0084-extension-levels-and-table-kind-registry.md): which nodes are open, quotas and the reclaim policy are administrator settings; the rules are all in the core and not open to extensions.

<!-- translation-source-sha256: b1a149951e8b0a39d7b0bb731c41052b55729dc3b33980e482a9e5d287dc3384 # ADR 0173: Compute containers are a native platform feature; SSH goes through one gateway; container ports are dialed inside the network namespace -->

<!-- translation-source-sha256: 1ae482c0c2854f2b939b253de4484abf8b00fc32c97d441e05c15b59e41b343f ## Background -->

<!-- translation-source-sha256: df7bc9f075aa8855654f713612f179bae98e4e2dbcc6fc967b389aa18aa99e6c ## Decision -->

<!-- translation-source-sha256: f16a2a7474ad3c9c0e2552ba49311136d14ca92c910ad9a1ea855aa41f63f209 ## Rejected approaches -->

<!-- translation-source-sha256: 4e9f0ec82a19a4e5b6782e2ac6fdb03d7d3fc7f870442614988b2d25554abefb ## Limits -->

<!-- translation-source-sha256: cee6d2625b05d9627311ed43711dda9c694f5f7c3c175c723635fb7cd5dc99d5 ## Extension level -->
