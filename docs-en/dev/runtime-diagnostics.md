# Runtime Checks and Failure Diagnostics Rules

This page defines the placement and contract for node onboarding prechecks, runtime diagnosis (`doctor`), launch preflight checks, container/Kubernetes runtime compatibility guards, and runtime failure classification. Read this page before adding or modifying any of those paths; check/error wire contracts follow [ADR 0067](../adr/0067-runtime-outcomes-as-codes.md), and vendor/device-grant seams follow [Adding a New Accelerator Vendor](add-accelerator-vendor.md).

## Placement by User Case

Put each check or compatibility mitigation in the **earliest stage where the fact is reliably observable and matches the user's workflow**, without inventing parallel mechanisms:

| Stage | User Case | Code Location | When It Applies |
|---|---|---|---|
| **Onboarding Precheck** | **Before** adding a compute node or Kubernetes cluster, catch static host/cluster conditions that block onboarding or first container launch | Host SSH: `internal/server/provision/precheck.go`<br>Kubernetes: `internal/server/kubemanifest/check.{go,sh}` (generates `gpuworks-precheck.sh`) | Static read-only host/cluster prerequisites verifiable before the agent runs; independent of engine images or specific models. |
| **Runtime Diagnosis (`Doctor`)** | After a node is joined, diagnose runtime failures or configuration drift via the console **Diagnose** button or `gpuworks-agent doctor` (including nodes joined via `install.sh` that bypassed SSH precheck) | `internal/agent/app/doctor*.go`, `internal/agent/app/card_smoke*.go`, `internal/agent/gpu/cardsmoke/`, `internal/server/diagnostics/` | Host driver state, container runtime config, binary ownership/permissions, per-card runtime smoke, RDMA/UCX state, and similar live facts. |
| **Launch Preflight** | During deployment evaluation or creation, judge the resolved `(hardware × topology × engine flags × runtime)` combination | `internal/server/deploy/launch_preflight.go`, `internal/server/deployment/launch_preflight.go` | Hard-reject **only provably unrunnable** combinations; emit non-blocking `messages.Warning` for host-dependent or unprovable risks. |
| **Runtime Compatibility Guards** | While building container specs or Kubernetes Pods, eliminate deterministic compatibility gaps automatically | `internal/agent/engine/`, `internal/agent/runtime/kube/` | Narrowly scoped, side-effect-free fixes that leave normal paths untouched (for example, adding companion env vars only when `libvgpu.so` is injected, never on whole-card launches). |
| **Post-Launch Failure Classification & Probing** | When an instance fails to start, times out, or misbehaves while serving, surface a localized root cause and remediation | `pkg/enginelog/failure.go`, `internal/server/healthcheck/` ([ADR 0043](../adr/0043-health-by-probe-not-rules.md)) | Model-, kernel-, or engine-version-dependent failures that cannot be reliably predicted pre-launch; classify external logs into structured codes only after actual failure or timeout. |

When a single host defect affects both onboarding and later runtime drift (for example, `/usr/bin/runc` not owned by `root` on an Ascend host using `ascend-docker-runtime`), onboarding precheck and `doctor` serve different user cases and may share the same detection rule—provided both scope themselves strictly to the matching vendor and runtime so unused runtimes never see false positives.

## Hard Invariants

### 1. Codes, States, and Localization (ADR 0067)

- Every check result uses `id` (`lower_snake`), `status` (strictly the five `proto.Check*` values: `pass`/`warn`/`fail`/`skip`/`na`; `skip` and `na` must never render as pass), `code` (`UPPER_SNAKE`), `params`, and optional `evidence`/`recheck` (note: the shell-only Kubernetes precheck script in `internal/server/kubemanifest/check.go` prints line-oriented `kubemanifest.CheckCode` tokens rather than JSON `proto.Check*` structs).
- Define agent↔server shared codes in `internal/proto`, server-only codes in `internal/server/messages`, and engine log failure codes in `pkg/enginelog`; call sites always reference constants, never string literals.
- Add en/zh copy under `ui/src/i18n/locales/{en,zh}` in the same change for every new code; English text is fallback only.
- Parse external text (container runtime stderr, engine logs, Kubernetes/HAMi responses, SSH output) only at the adapter boundary that invokes the external system, converting immediately to a code; never parse internal Go error text.

### 2. Zero-Disruption Onboarding and Diagnostics

- Onboarding prechecks, install scripts, and `doctor` must preserve running host workloads: never unconditionally restart host container runtimes (`docker`, `containerd`, or `k3s`), which would terminate existing containers on shared hosts.
- When host runtime reconfiguration is required, emit explicit remediation commands for the operator to run in their own maintenance window.

### 3. Runtime Failure Classification Boundaries

- Every new `pkg/enginelog` classification rule must include a real failure log fixture under `testdata/` and unit tests proving that **healthy startup logs do not match**.
- Some log lines (such as vLLM slow-init `INFO` notices) also appear during healthy startups; use them as failure causes only when the instance actually fails or times out, never as standalone failure triggers on a healthy instance.
- Whether a serving deployment actually answers requests is judged by the minimal live inference probe in [ADR 0043](../adr/0043-health-by-probe-not-rules.md), not by heuristic threshold rules, and HTTP 200 from `/health` does not by itself guarantee inference succeeds.

### 4. Kubernetes and Shared-Scheduler Contracts

- **Never parse Kubernetes node `Status.Capacity`, `Status.Allocatable`, or Pod resource fields with `strconv.Atoi`**: Kubernetes `resource.Quantity` serializes integers such as `1000` or `4000` as `"1k"` or `"4k"`. Always use a small **stdlib-only** Quantity parser inside `internal/agent/runtime/kube/kubeapi` (**never** import `k8s.io/apimachinery` or `client-go`, per [ADR 0052](../adr/0052-kubernetes-nodes.md) Decision 4).
- When creating plain device-plugin hold Pods (`cards_borrow.go`) or instance Pods (`podspec.go`) that request extended resources (`nvidia.com/gpu`, `nvidia.com/gpumem`, vendor device plugins), **set identical values in both `Requests` and `Limits`** so strict `requests == limits` admission webhooks accept the Pod without relying on late API server defaulting. HAMi hold Pods (`cards_hami.go`, guarded by `TestHAMiHoldPodNamesTheCardAndGoesThroughHAMisScheduler`) and ACK shared-GPU hold Pods (`cards_ack.go`) currently keep their cluster-verified `Limits`-only shape; changing them to also set `Requests` requires real-cluster HAMi/ACK webhook verification and an update to ADR 0052 and unit tests.
- Changes to Kubernetes card borrowing or HAMi integration must follow [ADR 0052](../adr/0052-kubernetes-nodes.md) and stay in sync with [Connect a Kubernetes Cluster](../how-to/connect-kubernetes.md).

### 5. Documentation Sync

- Any newly identified hardware/runtime pitfall, new `pkg/enginelog` failure code, or K8s/HAMi compatibility caveat must update [Troubleshooting](../how-to/troubleshooting.md) or [Connect a Kubernetes Cluster](../how-to/connect-kubernetes.md) in the same change, with `docs-en/` translation and source-hash markers kept in sync per `CLAUDE.md`.
- Upstream component bugs (such as specific HAMi version defects) belong first in the relevant how-to and troubleshooting guides; put into code only what can be safely observed or mitigated.

## Review Checklist

1. **Right stage**: Does the check or mitigation live in the stage matching its user case (onboarding precheck / `doctor` / launch preflight / runtime guard / failure classification), with no false positives on unrelated vendors or runtimes?
2. **Contract compliance**: Do all new checks and failures use ADR 0067 constant codes, the five-state enum, typed params, and matching en/zh locale entries?
3. **Zero disruption**: Do onboarding, precheck, and diagnostic paths avoid unconditionally restarting `docker`, `containerd`, or `k3s`?
4. **Kubernetes boundary**: Are Kubernetes resource quantities parsed via stdlib-only Quantity parsing in `kubeapi` (no `strconv.Atoi`, and no `k8s.io/apimachinery` / `client-go` imports)? Do plain device-plugin hold Pods and instance Pods set equal `Requests` and `Limits` for extended resources (and do any HAMi/ACK hold-Pod changes include real-cluster verification plus ADR 0052 updates)?
5. **Classification fixtures**: Do new `pkg/enginelog` rules include both failure fixtures and non-matching healthy-log tests?
6. **Docs synced**: Are both Chinese and English troubleshooting/Kubernetes docs updated, with `make check-doc-links` and `make check-translations` passing?

<!-- translation-source-sha256: cbb73a52102563c4e361b604a05d75e17b72c29b668b6712d27ca5ebabf5d5ee # Runtime Checks and Failure Diagnostics Rules -->

<!-- translation-source-sha256: 86e48db44362d8f2f662ce0c48b829783bb474d5d837e4ae83494554a4244bc6 ## Placement by User Case -->

<!-- translation-source-sha256: 9cc2c8e3fcb2a146716c4065f40fa0a09ff864c6f88aff272f5be2caf4aeaf4c ## Hard Invariants -->

<!-- translation-source-sha256: c4b71fd3d5ec1618059f765537796a9ea28dfc1f9cc98ebd8886043a55cdb4cf ### 1. Codes, States, and Localization (ADR 0067) -->

<!-- translation-source-sha256: 10e4676ab5f787e2d9184719e5120adeb77872bdfda2cbd94f28a4b35e9baa1d ### 2. Zero-Disruption Onboarding and Diagnostics -->

<!-- translation-source-sha256: 22a2eb28991add9ddb3b772a5c3c682a172314cfc708c582a850f75d9903c752 ### 3. Runtime Failure Classification Boundaries -->

<!-- translation-source-sha256: f35d070af9f0346e31a9ecab89b06796064bce4e5a6e1b2b43fa867ae7e4ee6d ### 4. Kubernetes and Shared-Scheduler Contracts -->

<!-- translation-source-sha256: c039afcc78f700f7c3548b3af7f05273c7888e426b153dcf4ced138a51e32b12 ### 5. Documentation Sync -->

<!-- translation-source-sha256: d75c57fa648794d49b1cfb7c3b240097be9b4669ea0dd15b3787bd7a64a4181b ## Review Checklist -->
