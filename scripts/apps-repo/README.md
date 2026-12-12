# scripts/apps-repo

Produces the first-party apps repository (`gpuworks-app-references`) from this
repository's `apps/` directory. Nothing is pushed anywhere; the script writes
into a local directory.

```bash
scripts/apps-repo/extract.sh --platform . --dest ../gpuworks-app-references --commit
```

| Option | |
|---|---|
| `--platform DIR` | The platform checkout to read the contracts from (default: the one the script is in). |
| `--apps DIR` | A git checkout whose `apps/` tree is copied (default: `--platform`). The platform no longer holds `apps/`: point this at a worktree of a commit that still has it. |
| `--dest DIR` | The apps repository (default: `gpuworks-app-references` beside the platform checkout). Created with `git init -b main` when it is not a repository. |
| `--commit` | Commit the result: "Import the first-party apps from gpuworks `<sha>`" for the first commit, "Sync from gpuworks `<sha>`" after that. No commit when nothing changed. |

## What it does

It reproduces the destination tree from the platform tree at a given commit:
everything in `--dest` except `.git` is removed first, so a re-run against the
same platform tree gives the same files (no diff), and nothing in the generated
repository is edited by hand that the script would not reproduce.

1. Copies the working-tree files of `apps/` (tracked, or untracked and not
   ignored). `apps/internal/runkit` and `apps/internal/apptest` become
   `sdk/go/runkit` and `sdk/go/apptest`; every other directory keeps its path.
2. Rewrites the copied files with small perl substitutions: import paths to
   the `gpuworks.ai/app-references/...` modules, the golden-vector path (to the
   vendored copy `sdk/go/runkit/testdata/identity_golden.json`), links into the
   platform's `docs/` (to prose naming the file), commands that assumed the
   platform checkout, hello's test that reads the platform's tutorial (it now
   needs `GPUWORKS_PLATFORM_SRC` and skips without it), and the acceptance
   image's build context (the apps
   repository root; its Dockerfile, Dockerfile.dockerignore and the compose
   `build:` block).
3. Injects `x-gpuworks.version` (from `versions.txt`) and
   `x-gpuworks.requires: {platform: ">=26.12"}` into each `compose.yaml`
   that lacks them.
4. Copies `overlay/` verbatim, filling `@PLATFORM_COMMIT@`, `@GO_VERSION@` and
   `@YAML_VERSION@` (from this repository's `go.mod`). Overlay files only add:
   one that would replace a copied file is an error.
5. Writes `SOURCE` (platform commit, its date, whether the source files had
   uncommitted changes) and, through the destination's own
   `scripts/vendor-contracts.sh`, vendors the platform's `appspec` package
   (tests excluded), the identity golden vectors and the job result schema into
   `sdk/go`, with their sha256 in `sdk/go/CONTRACTS`.
6. `gofmt` on the copied Go files (not the vendored reader) and an offline
   `go mod tidy` in every module (`GOFLAGS=-mod=mod GOPROXY=off`; when that needs
   the network, the `go.sum` lines come from this repository's `go.sum`).
7. Post checks: it fails, printing the lines, when any file in the result still
   names the platform tree (`gpuworks.ai/gpuworks/`, `apps/internal`,
   `apps/<app>`, `internal/server`, `../../docs`, `pkg/extapi`, ...), when an app
   with Go code has no `go.mod`, or when `sdk` holds a `compose.yaml` (the app
   index would list it).

`platform.pin` is written with the platform commit the sources were taken from.
When the platform's source files have uncommitted changes (SOURCE says so) the
pin names a commit that does not hold them: commit first, then re-run.

## Files here

| | |
|---|---|
| `extract.sh` | The script. |
| `versions.txt` | The `x-gpuworks.version` of each app whose compose file has none (`<app directory name> <version>`). An app's version is independent of its image tag. |
| `overlay/` | Files that are not copied from `apps/`: README, NOTICE, `.gitignore`, Makefile, `platform.pin`, the CI drafts, `go.mod` of every module, the sdk's README and contract test, per-app `release.json` (and NOTICE for an app without its own), `scripts/vendor-contracts.sh`. |

No whole-file overlay replaces a platform file. Where a copied file needs more
than a path change (the acceptance Dockerfile, its `.dockerignore` and compose
build context) the script edits it with line-level substitutions and asserts
that they found their text, so a rework of those files that changes their shape
stops the script instead of producing a wrong file.

## When to re-run

Whenever `apps/` changes while the apps still live in a platform checkout
(the acceptance app's rework was the last such change). Run it from a clean
platform checkout at the commit to extract, with `--apps` naming a worktree
whose `apps/` tree is the one to publish, then commit with `--commit` (or
review the diff in the destination first). A changed app needs a new version
in `versions.txt` (published versions are immutable); a new app needs a line
there, an overlay `go.mod` for a new Go module, and an entry in the Makefile
and CI drafts (`APPS`, `dir_<app>`, the `image-<app>` and `test-<app>` targets,
the app list in `apps.yml` and `release.yml`). An app that carries its own
`NOTICE` gets none from the overlay. Afterwards regenerate the embedded
snapshot: `make apps-snapshot APPS_REPO=<the apps repository>`.

After the platform deletes `apps/`, the apps repository is the source of truth
and this directory goes with it.
