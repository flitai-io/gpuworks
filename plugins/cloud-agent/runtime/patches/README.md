# Hermes v0.22.6 compatibility patches

Upstream source is pinned to NousResearch/hermes-agent commit
`f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab` (v0.22.6).
These independent source patches preserve upstream attribution. Our contribution
is authored by Chen Zhang <chen.zhang@zstack.io>; each patch includes its sign-off.
No upstream commit is rewritten.

| Patch | SHA256 | Explicit opt-in |
| --- | --- | --- |
| hermes-0.22.6-small-context.patch | 621270f7a2227bc843978146aa57ef3b2dafad01712df713d776d2759928aa37 | HERMES_ALLOW_SMALL_CONTEXT=1 |
| hermes-0.22.6-foreground.patch | 307d2dc368abd8203454b1e1a32a38f7eb0261a46e510a34a9f332e76ea50863 | HERMES_FOREGROUND_ONLY=1 |

Apply each with `git apply --check PATCH` then `git apply PATCH` in a clean copy
of the pinned source. Reversal uses `git apply --reverse PATCH`. The independent
patches touch disjoint files. Source and resulting file hashes are recorded in
the adjacent `*-source-sha256.json` and `*-patched-sha256.json` files. The image
builder must validate the upstream commit, patch hashes and resulting source
hashes before enabling either opt-in. Runtime's compatibility manifest binds
those facts; merely setting an environment variable is insufficient provenance.

The small-context patch leaves the official 64,000-token minimum unchanged by
default. Explicit compatibility accepts only matching actual/configured integer
windows of at least 16,384 tokens, excluding booleans and coerced strings before upstream config coercion. A
compression helper shares that allowance only for the exact same provider,
model, normalized HTTP endpoint and nonempty credential. Independent auxiliary
routes retain their official floor. Per-call context facts use the existing
context-local route scope. This patch cannot independently prove a backend's
actual window: GPUWorks must obtain it from the authorized Host model snapshot
and validate the deployment epoch. It neither inflates context nor changes model
weights, and does not establish upstream support for 16K models.

The foreground patch is disabled by default. When explicitly enabled, it rejects
Hermes-managed background, PTY and persist-on-release requests, disables automatic
yield/promotion to background, and bounds foreground execution to 600 seconds,
including an excessive configured default. Local process-group ownership remains
held through the existing PID/start-time guarded cleanup on return and error.
This covers Hermes-managed paths, not arbitrary shell daemon escape or external
services. VM lifecycle and model-broker authorization remain separate controls.

Validation used independent copies of the pinned source on vllm-test, without
live service, Docker, sandbox or model operations. Both patches passed fixed-source
`git apply --check`; the small-context patch also passed independent apply and
file comparison. `test_small_context.py` passed seven stdlib tests of actual edited
guards (47 MiB peak, no swap). `test_foreground.py` passed four stdlib tests of
actual planning/yield/ownership methods (22.1 MiB peak, no swap). Both ran in
512 MiB cgroups with CPU and external time limits. AST fixtures stub discovery and
process operations: they do not establish full Agent startup, live process-tree
cleanup, compression quality or end-to-end model compatibility. Those checks
must accompany the final template acceptance.

A subsequent real-process regression (`test_foreground_process.py`) loaded the
patched `LocalEnvironment` with the fixed upstream dependencies in a separate
remote task cgroup (512 MiB, swap disabled, 60-second external limit). Four cases
passed: short successful execution; timeout with a recorded same-group child;
normal leader exit with a redirected sleeping child; and default-mode child
survival followed by test-owned identity-checked cleanup. The leader-exit case
observed exit code zero and the live child in that exact owned process group
before calling the original cleanup method, then confirmed the child absent or
zombie after return. Peak memory was 57.3 MiB, no swap. This does not test setsid
escape or arbitrary daemons. Upstream ResourceWarnings for a running Popen and
an unclosed timeout pipe remained visible in the preserved test log; they did
not change the recorded child termination assertions.
The earlier fixture initialization diagnostic is retained in `process-final.log`;
its observation field was moved before superclass initialization and the cases
rerun. Production patch hashes did not change.
