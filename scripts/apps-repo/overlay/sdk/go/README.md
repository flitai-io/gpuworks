# The apps' Go sdk

Module `gpuworks.ai/app-references/sdk/go`. The one piece of code the apps share, as an
explicit dependency: an app lists it in its `go.mod`, nothing is copied between
app directories.

| Package | What it is | Used by |
|---|---|---|
| `runkit` | The verifier of the platform's signed identity header (`X-GPUWorks-Identity`) and the writer of a job's result file (`GPUWORKS_RESULT_FILE`). Standard library only, so an app binary imports it without pulling in any dependency. | the apps' binaries and tests |
| `apptest` | Test helpers that hold an app's `compose.yaml`, and the result files its jobs write, to the platform's own reader. Test support only; no app binary imports it. | the apps' tests |
| `appspec` | The platform's own reader of an app's `compose.yaml` and of a job's result file, vendored unchanged (see below). | `apptest` |

The module is not tagged yet. Until it is, each app requires it at `v0.0.0`
with a `replace` directive pointing at this directory (the same arrangement the
platform uses for its own extension API module); tag it, drop the `replace`
lines and require the tag when an app is built outside this repository.

## Vendored platform files (contracts)

Three things the apps are held to are the platform's, not the apps':

| Vendored file | Why |
|---|---|
| `appspec/*.go` (not the tests) | the platform's reader: an app's tests parse their compose file with the code the platform runs, so a file the platform would refuse fails the app's test |
| `runkit/testdata/identity_golden.json` | the identity header's golden vectors: what the platform's signer produces, which `runkit` and the apps' verifiers must accept |
| `apptest/testdata/app-result.schema.json` | the JSON schema of a job's result file |

They are copied unchanged from the platform repository. `CONTRACTS` records the
platform commit they came from and the sha256 of each file, with its path in
the platform repository; `contracts_test.go` fails when a vendored file no
longer matches (a hand edit, or a refresh that did not rewrite `CONTRACTS`), and
`make check-contracts` at the repository root compares them with the platform
source at the commit `platform.pin` names. To refresh them, re-run the
extraction script in the platform repository, or run `make vendor-contracts`
(it reads the commit in `platform.pin` from `PLATFORM_SRC` and rewrites
`CONTRACTS`).

## Tests

```bash
cd sdk/go && GOWORK=off go test ./...
```
