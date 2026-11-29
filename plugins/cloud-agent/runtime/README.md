# CubeSandbox runtime

The provider uses the public TencentCloud CubeSandbox Go SDK pinned to
`34c8bc15d582e5dce65f419aa01f1e4d0e7ffcf5` and public CubeAPI. It never calls
CubeOps private routes or applies source overlays. OpenClaw is an installed
upstream executable; its public Gateway `/v1/responses` endpoint is enabled.

The adapter allows up to three minutes per control request when SDK
`RequestTimeout` is unset, while honoring an explicit positive value and caller
cancellation. This bounds cold VM creation on slow storage. A timeout still
has an unknown outcome: retain the operation ID and reconcile it; do not retry
allocation merely because the sandbox is absent from List. In the tested Cube
version, cancellation can occur after VM allocation but before spec persistence.

New Hermes workspaces use `cube-rootfs-pause-v1`: the native writable sandbox
disk contains the entire Hermes home, and the public Pause/Connect lifecycle
persists and restores it. Idle release pauses the sandbox; it does not kill it.
This avoids a demonstrated compatibility failure in the test deployment's PVC
virtiofs mount: both pathname and descriptor truncation returned ENOENT, and a
real SQLite DELETE-journal transaction failed with a disk I/O error. That finding
does not establish that every CubeSandbox PVC deployment has this defect.

Existing workspaces retain `cube-pvc-v1`. Storage identity is immutable and must
match sandbox metadata before reuse. A missing previously bound rootfs sandbox
must not be replaced with a new empty sandbox. Its local snapshot must be
restored, or the user must explicitly start a new workspace. These are node-local
durability guarantees, not cross-node failover or recovery after Kill. Exported
history and completed artifacts do not constitute a full Hermes home backup.
The runtime checks truncation and an actual SQLite commit/rollback/reopen in a
new private temporary directory before starting Hermes; it never probes native
state files or bypasses the upstream profile ownership lock.

`portable_vm.py` prepares an independent KVM guest using a read-only qcow2 base,
SLIRP networking and explicitly bound loopback SSH/API/proxy forwards. It does
not install or start Docker on the physical host. Launch requires a finite
cgroup memory limit, zero swap and usable KVM. Run it in a service with
`MemoryMax=12G`, `MemorySwapMax=0`, `CPUQuota=400%`, `RuntimeMaxSec=14400` and
`TimeoutStopSec=15`. Preparation refuses existing directories; relaunch refuses
existing PID or QMP sockets until ownership and liveness have been inspected.
The finite runtime above is for validation runs. An explicitly retained service
can omit the runtime deadline while keeping the memory, swap, CPU and stop
limits. It must retain its VM disks, read-only base image and QEMU runtime paths.
After an unclean exit, inspect the exact owned PID/socket before relaunching;
the launcher deliberately does not remove stale-looking files automatically.

Before any guest installer runs, `guarded_install.py` requires the exact
cloud-init VM identity, a boot ID different from the physical host, verified
KVM/QEMU virtualization, guest root and finite memory/no-swap cgroup limits.
Its exclusive evidence file records host and guest boot IDs and network
namespace IDs. Namespace inode numbers alone are insufficient across kernels.
The installer receives an explicit guest Docker socket through `DOCKER_HOST`;
no second host daemon is allowed. The upstream installer may manage the
independent guest's own Docker and network services.

Capture physical-host networking with `network_baseline.py` before and after
installation and cleanup. Compare links, addresses, bridge membership, routes,
iptables/DOCKER-USER order, nftables and existing daemon endpoints/namespaces.
Any unavailable firewall read is missing evidence, not a successful comparison.
Never restore an entire firewall snapshot or alter existing services to make a
comparison pass. Only task-owned VM/process/unit resources may be cleaned up.

The Cube template must contain official envd, Python 3 and OpenClaw, expose
ports 49983 (envd) and 18789 (Gateway), and report **2 CPUs / 2048 MiB** through
public SandboxInfo for the default plugin configuration. Sandbox CPU/memory
allocation is a template property; Create cannot override it. The provider
rejects an observed allocation that differs from the requested facts.

Each workspace receives an owner-scoped, deterministic HMAC-named standard
Cube persistent volume mounted at `/root/.openclaw`. `/workspace` points to
its `workspace` directory. OpenClaw sessions, authentication files and user
files therefore persist together. Provider secret changes alter these volume
names and Gateway credentials; persist the secret and back it up securely.
A caller-supplied deployment credential is a workspace broker token, never the
host deployment's inference credential. Its endpoint must be reachable from
inside the sandbox; the plugin broker routes to exactly the bound deployment.

Idle persistence issues `sync` then standard `Pause(wait=true)`. This API
atomically saves the sandbox and releases its running MicroVM. Only a confirmed
paused state returns `PersistResult.Confirmed`; Stop validates that result.
No synthetic snapshot ID is reported. Wake reuses the original operation ID,
connects the paused sandbox, configures the same deployment and waits for the
actual Gateway readiness route before returning ready. Delete of a paused
sandbox uses public DELETE directly, without waking it. Volumes are retained
for account data retention; resource deletion does not delete account data.

Hermes rootfs resumes may retain the gateway restored by native Pause. This
requires explicit lifecycle authorization, the original unexpired broker
generation, the same owner/workspace/sandbox/operation/model epoch, a versioned
configuration digest, matching live PID and start ticks, and unchanged runtime
configuration and paths. Template proofs and the full authenticated listener,
capability and session-store readiness checks still run. Near-expiry credentials,
explicit drain and configuration changes take the cold configuration path.
Paused leases cannot use the broker; ordinary pause retains credentials only
until their original expiry so the same workspace can resume without restarting
Hermes. Repeated resumes do not extend that expiry. Gateway reuse avoids
restarting Hermes; it does not bound the native provider's snapshot preparation
or resume latency.

Metrics sample CPU deltas and used memory from that sandbox's independent
MicroVM `/proc`, through standard envd command execution. They are neither
node totals nor quotas. Paused observations never wake the sandbox. Real
acceptance must additionally verify that the corresponding CubeShim process
and cgroup disappear after pause, and that actual OpenClaw session files and
user files survive a complete pause/resume cycle.

Create failures with uncertain outcomes retain their operation ID. Reconcile
matches owner/workspace/operation metadata; multiple matches are an error.
An empty reconciliation after an uncertain request is not proof that creation
failed: keep the lease unresolved and do not create another sandbox blindly.

The first release provides file read/write/edit and foreground commands through
the standard `coding` profile intersected with
`tools.allow: [read, write, edit, exec]`. It does not expose the full OpenClaw tool
catalog: cron and session scheduling are excluded from both tools and schemas.
It also keeps `tools.deny`: `process`, `sessions_spawn`, `sessions_yield`,
`subagents`, and `sessions_send`. In pinned OpenClaw 2026.5.7,
`src/agents/pi-tools.ts` derives `exec.allowBackground` from whether the `process`
tool is allowed. `src/agents/bash-tools.exec.ts` then ignores `background` / `yieldMs`
and waits for the foreground result when it is false. Read/write/edit/exec
remain available. The installed source equivalents are
`dist/pi-tools-DepR0oGW.js`, `dist/bash-tools-pXtGai04.js`, and
`dist/tool-policy-shared-Ce8ZI4la.js`.

This policy disables OpenClaw-managed background execution and session
delegation. The first release does not promise resident jobs deliberately
detached with shell constructs such as `nohup` or `&`; these may be saved and
paused together with the idle sandbox. Removing the `process` tool is not a
kernel restriction on arbitrary shell descendants. `response.completed` is
therefore a main-run completion signal, not proof that every OS process exited.

The Agent context budget reserves 512 tokens below the actual deployment window;
the model's `contextWindow` and output budget retain their deployment values.
For windows up to 16384, standard compaction settings reserve output tokens plus
512 and retain at most 2048 recent history tokens. Both reserve and reserve floor
are explicit: Pi's defaults reserve 16384 and retain 20000, which do not fit this
small window. In pinned 2026.5.7, `context-window-guard-pKyaGl65.js` resolves the
Agent cap, `pi-embedded-Bcz04p2i.js` passes it to the runtime model and compaction,
and `pi-settings-DjLBMmOQ.js` applies these reserve/retention settings. Compaction
appends a summary entry to the session transcript; it does not erase account
files or the persistent volume. A token estimate can still undercount an entire
prompt: vLLM's overflow count may saturate at the allowed input length plus one.

The GPUWorks model explicitly enables standard
`compat.supportsUsageInStreaming`: OpenClaw otherwise disables usage for custom
provider URLs during model normalization. The broker supports usage chunks, so
Pi can retain actual input/output usage instead of only estimating context size.

Gateway configuration has a separate 60-second command budget for stopping its
previous owned process, atomically syncing configuration and PID records, and
starting the replacement. Readiness retains its independent 100-second budget.
A workspace-local lock in the sandbox's `/run` rejects concurrent configuration;
readiness holds a shared lock so another configuration cannot replace its process.
`/run/cloud-agent-gateway-state.json` contains only phase, elapsed time, exact PID
identity and error type. A timeout leaves the operation unresolved: inspect that
state and the process before a normal owner retry. Do not infer readiness from
the `started` phase, or blindly repeat writes and launches after an unknown result.

## Managed Hermes templates

New Hermes workspaces use Hermes Agent v0.22.6, upstream commit
`f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab`, with Python 3.14.9. Existing
OpenClaw workspace kinds and volumes remain unchanged. Hermes persists
`/root/.hermes` (including `state.db`, native sessions and workspace files);
`/workspace` names its workspace directory. `database.journal_mode: delete`
is an upstream setting suitable for this remote mount. Runtime configuration,
broker credentials and PID identity are kept under `/run/cloud-agent-hermes`;
the normal Hermes `config.yaml` path points there. Resume replaces only the
owned gateway process and waits for native API readiness.

The fixed upstream release requires 64000 context tokens by default. This
installation retains the actual Qwen deployment's 16384-token window and uses
two separate, explicitly enabled compatibility patches under `patches/`:

- Small context: `HERMES_ALLOW_SMALL_CONTEXT=1`, with an explicit actual context
  of at least 16384. The upstream default remains unchanged when unset.
- Managed foreground commands: `HERMES_FOREGROUND_ONLY=1`, rejecting managed
  background/PTY/persist requests and automatic promotion, with bounded waits
  and identity-checked process-group cleanup. It does not contain arbitrary
  shell daemons deliberately detached by the user.

The canonical bundle manifest pins both patch digests and every affected source
file. The provider requires an exact template-ID to bundle-SHA mapping, verifies
that manifest and the installed files, then enables the two switches. Merely
setting an environment variable is insufficient. The 2048 output ceiling is
implemented by the workspace model broker: this Hermes custom-provider profile
has no effective public `model.max_tokens` setting. Both the main model and
compression model retain their real context length.

The provider uses the public `/v1/runs` API through the portal adapter and the
native session endpoints. Readiness requires `run_submission`, `run_status`,
`run_events_sse` and `session_resources`, then authenticates a collection read
at `/api/sessions?limit=1` and checks `/health/detailed`. This fixed version has
no `session_history` capability flag. Before pause, native work counts provide
an additional veto; its process-completion queue count alone does not prove
that arbitrary background OS processes have exited.

### Build and data-plane requirements

`build_hermes_oci.py` creates a new OCI layout without a Docker daemon. Its
inputs are the pinned source with both patches applied, a prepared Python
venv, the exact compatibility manifest, read-only standard Ubuntu/Python/git
assets, and `--envd` pointing to the official binary. Never substitute an old
Agent wrapper or private CubeOps RPC implementation for envd.

Pass a dedicated directory owned by the build user as `--task-root`. Prepare
`git-source/`, `venv/` and `compat-marker.json` there and keep the writable
source and dependency directories private to that user. Put the standard
Ubuntu and Python assets under the separate `--assets` directory. Run the
builder in the remote task's bounded cgroup:

```sh
python3 /path/to/plugins/cloud-agent/runtime/build_hermes_oci.py \
  --task-root /path/to/task/hermes \
  --assets /path/to/read-only-assets \
  --envd /path/to/official/envd
```

The build writes `image-oci/` and `image-provenance.json` inside the task root.
It refuses existing images, intermediate tar files and provenance. Prepare a
new task directory to retain the outputs of a previous or interrupted build.

The official envd asset is 10,457,272 bytes, SHA256
`58a75cbde0fd1bb79befe77589ad34e49a0d6795ea5e36bba23ffaf93192caef`,
from `ghcr.io/tencentcloud/cubesandbox-base@sha256:127ca10b571c9790f8f08794fa91196edca86baba69acc86ff9995589bda68aa`
(tag `2026.16`). The template builder explicitly runs `/usr/bin/envd` with
`-port 49983 -isnotfc`; image `sleep infinity` alone does not start it. It
exposes both 49983 and the later Hermes API port 8642, probing only
`49983/health` while preparing the template. This proves SDK data-plane
readiness; the provider separately proves configured Hermes readiness after
credentials are installed.

In fixed CubeAPI v0.7.3, **template-build CPU is in millicores**:
`CPU=2000` and `Memory=2048` request 2 vCPU and 2048 MiB. Sandbox `CPUCount=2`
remains a vCPU count. The provider checks the actual sandbox information and
samples its kernel CPU count; it does not replace these observations with a
requested quota. `runtime/template-builder` supports only new build/status
operations with durable receipts. The v0.7.3 rebuild API forwards an `extra`
object without replacing the original probe configuration; it is not a way to
repair that configuration. Failed receipts are preserved before a deliberate
new build with corrected, reviewed inputs.

### Paused scheduler quota

Releasing a paused MicroVM's CPU/RAM does not by itself release Cube's
scheduler reservation. The fixed official lifecycle policy defaults to
`host.quota.paused_resource_release_ratio=0`: paused accounts still reserve
CPU and memory quota. That can reject a new sandbox while the node has ample
physical memory and no running MicroVM.

For an execution node intended for this idle-saving workflow, set
`host.quota.paused_resource_release_ratio: 1.0` in the **YAML file named by
Cubelet's `dynamic_config_path`**. Do not place this setting directly in the
TOML file or restart CubeMaster. The official Cubelet watcher supports fsnotify
and a ten-second poll, and recomputes existing paused reservations. Disk and
MicroVM-count quotas remain charged. The offline guest installer writes this
setting after starting Cube. Verify the node's quota advertisement and a
pause-to-create handoff against a real execution node.
