# gpuworks-app-references

The first-party apps of the [gpuworks](https://github.com/flitai-io/gpuworks)
GPU cluster platform. Each app is independent: its own directory, its own
version, its own image and its own tests. The platform lives in its own
repository; this one holds only the apps and the small Go sdk their tests and
binaries share.

An app is **a compose file, not a plugin**. `compose.yaml` is a Docker Compose
file plus an `x-gpuworks` extension that tells the platform what the app is
called, which service is the web page, which services are jobs, what resources
and permissions they ask for and how the app's data is kept. The platform
reads the file, runs the containers it describes and shows the app in its
console; the app's code is whatever the image holds. Every app here also runs
without the platform, with plain `docker compose`.

| App | Directory | What it is |
|---|---|---|
| `acceptance` | `acceptance/` | Hardware acceptance tests for GPU nodes: GPU burn-in (gpu-burn) and collective communication (nccl-tests), one job per check, with a web page that lists the runs. Go. |
| `evalscope` | `evalscope/` | Model evaluation: upstream EvalScope with patches and Eval Studio, a guided web interface. Python and TypeScript. |
| `hello` | `examples/hello/` | The example app of the platform's tutorial "Build and package your first app". Standard-library Go, meant to be copied. |

Documentation of the formats lives in the platform repository: the app file
format in `docs/reference/app-format.md`, the app index format in
`docs/reference/app-index.md` and the tutorial in
`docs/tutorials/build-an-app.md`.

## Layout

```
README.md  LICENSE  NOTICE  Makefile  platform.pin  SOURCE
sdk/go/              Go module gpuworks.ai/app-references/sdk/go (runkit, apptest, appspec; CONTRACTS)
acceptance/          one app
evalscope/           one app
examples/hello/      one app
.github/workflows/   CI drafts (platform, apps, index, release)
scripts/             vendor-contracts.sh
index/               build output of `make index` (ignored by git)
```

An app directory holds:

| File | |
|---|---|
| `compose.yaml` | The app. `x-gpuworks.version` is its Semantic Versioning version and `x-gpuworks.requires` the platform releases it runs on. |
| `Dockerfile` | The image (apps whose image the platform does not build elsewhere). |
| `README.md` | What the app does, its parameters, how to run it with and without the platform. |
| `NOTICE` | Third-party software the image bundles, when there is any. |
| tests | The app's own, plus a test that holds `compose.yaml` to the platform's reader. |
| `release.json` | Optional, read by the index build: `{"changelog": {"en": "...", "zh": "..."}, "released_at": "<RFC 3339>"}`. Without `released_at` the build time is used. |
| `icon.svg` / `icon.png` | Optional, read by the index build. |

There is no shared code directory between apps other than `sdk/go`, an
explicit, versioned dependency in each app's `go.mod`. Go apps are their own
modules (`gpuworks.ai/app-references/acceptance`, `gpuworks.ai/app-references/examples/hello`,
`gpuworks.ai/app-references/evalscope` for its compose test); until the sdk is tagged
they build against it through a `replace` directive.

## Build, test and release an app

The Makefile drives everything. `GPUWORKS` is the platform's `gpuworks` binary
(it provides `app lint` and `app index`); by default `make platform` builds it
from the commit in `platform.pin`.

| Target | |
|---|---|
| `make help` | List the targets. |
| `make platform` | Build `.platform/bin/gpuworks` from `platform.pin`. `commit=<sha>` builds that commit of the gpuworks repository from a checkout at `PLATFORM_SRC` (default `../gpuworks`; `git archive` into `.platform/src`, `CGO_ENABLED=0 go build ./cmd/gpuworks`). If `release=<version>` is set, downloads that release's binary from `PLATFORM_RELEASE_URL` instead; the download is implemented but unused, because no platform release holds `app lint` and `app index` yet and the release channel is not decided. Use another binary with `GPUWORKS=/path/to/gpuworks`. |
| `make lint` / `make lint-<app>` | `gpuworks app lint <dir>` on every app, or one (`acceptance`, `evalscope`, `hello`). |
| `make test` | `test-sdk` and every `test-<app>`. |
| `make test-sdk`, `make test-acceptance`, `make test-hello`, `make test-evalscope` | Go tests of one module, with `GOWORK=off`. `test-evalscope` also runs the studio's Python suite when `pytest` and `evalscope` import, and prints that it skipped it otherwise; its TypeScript suite and the patched service's tests run inside the image build. `GOTESTFLAGS` passes flags to `go test`. `test-hello` also holds the platform's tutorial to the app's code (`TestTutorialQuotesTheApp`); the tutorial is in the gpuworks repository, so that test runs only with `GPUWORKS_PLATFORM_SRC=<a gpuworks checkout>` and is skipped otherwise (a failure with `GPUWORKS_TEST_STRICT=1`). |
| `make image-<app>` | `docker build` of one app's image with the right context. Never pushes. `image-evalscope` runs `evalscope/build.sh`, which downloads the upstream source and runs its test stage; it is large. |
| `make index` | Build the app index of every app into `index/` (`INDEX_OUT`) with `gpuworks app index build . --out index/`, then `gpuworks app index verify index`. `INDEX_BASE=<last published index>` (a directory or a bundle) keeps the versions that index lists. |
| `make bundle` | The same, also as `index.tar.gz` (`BUNDLE`), the file an administrator can upload to a platform. |
| `make check-contracts` | Compare `sdk/go/CONTRACTS` with the files at the commit `platform.pin` names in the platform checkout. |
| `make vendor-contracts` | Refresh the vendored platform files in `sdk/go` from that commit and rewrite `CONTRACTS`. |

To release a new version of an app:

1. Change the app and bump `x-gpuworks.version` in its `compose.yaml`
   (Semantic Versioning; the image tag in the file follows). **A published
   version is immutable**: the index build refuses a version it already lists
   with different content, so a changed file always takes a new version.
   Add `release.json` with the changelog of the version.
2. `make lint-<app> test-<app>` (and `make image-<app>`).
3. Open the change. CI (`.github/workflows/apps.yml`) lints, tests and builds
   the image of each app the change touches.
4. After it is merged, tag it `<app>/v<version>` (for example
   `acceptance/v0.4.0`). `release.yml` checks that the tag's version is the
   file's, and then would publish; publishing is disabled (below).

An app's version is independent of its image tag: `acceptance` keeps them
equal, `evalscope` tags its image with the EvalScope version it packages and
an image revision (`1.14.0-r7`) while the app's own version starts at `1.0.0`.

## The app index

The index is what a platform reads to list the apps it can install and the
versions of each: `index.json` plus every version's `compose.yaml` below
`<app>/<version>/`, with each file's sha256. `make index` builds it from this
tree. An index lists every version ever published, so a new build is given the
last published one as its base:

```bash
make index INDEX_BASE=/path/to/last-published-index   # a directory or an index .tar.gz
```

Without a base the index holds only the versions in the tree. A version that
is in the base must be byte-for-byte the file in the tree. `examples/hello`
is in the index too; build without it with `gpuworks app index build . --only
acceptance,evalscope` when it should not be offered.

## How the platform embeds a snapshot

The platform repository does not copy these apps by hand. It pins a commit of
this repository in its `apps.lock` file and `make apps-snapshot
APPS_REPO=../gpuworks-app-references` takes the compose files at that commit into the
platform build, so a platform release carries known versions of the built-in
apps. See the platform repository for the details.

## The sdk and its vendored contracts

`sdk/go` is documented in its own README. Its `appspec` package, the identity
golden vectors and the result schema are copied unchanged from the platform
repository: they are the platform's own reader and contracts, which the apps'
tests hold themselves to. `sdk/go/CONTRACTS` records the platform commit and
the sha256 of every vendored file; a test and `make check-contracts` keep them
honest. To refresh them, re-run the extraction script in the platform
repository (see below), or `make vendor-contracts` with `PLATFORM_SRC` at a
platform checkout holding the commit in `platform.pin`.

## Where this repository's tree comes from

The first tree was extracted from the platform repository's `apps/` directory
by `scripts/apps-repo/extract.sh` there (history was not carried over). `SOURCE`
records the platform commit it came from. The script is the way to reproduce
or update that import (it rewrites import paths and the paths into the
platform tree, and adds `x-gpuworks.version` and `x-gpuworks.requires`); see
its README in the platform repository. From the moment the platform deletes its
`apps/` directory, this repository is the source of truth and the generated
files (`SOURCE`, `sdk/go/CONTRACTS`, the vendored `sdk/go/appspec`) are
refreshed with `make vendor-contracts` instead.

## What is deliberately disabled

Nothing can publish from this repository yet:

- the `publish-image` and `publish-index` jobs in `.github/workflows/release.yml`
  carry `if: ${{ false && ... }}` and also need the repository variable
  `PUBLISH_ENABLED` to be `true`; enabling them is a reviewed change of its own;
- no workflow pushes an image or writes to a registry, and `make image-<app>`
  only builds locally.

Open product decisions, whose values in the workflows are placeholders: the
image registry and tag scheme, the URL the index is published at (and so where
`INDEX_BASE` is fetched from), and the platform release channel that will
replace building the pinned commit in CI.

## CI

`.github/workflows/` holds drafts that have not run yet:

- `platform.yml`: builds the pinned platform binary (checks out the platform
  repository at the commit in `platform.pin` and builds it, until a platform
  release has `app lint` and `app index`) and checks `sdk/go/CONTRACTS` against
  that commit. The pin moves by re-running the extraction script or by editing
  `platform.pin` and running `make vendor-contracts`.
- `apps.yml`: detects the app directories a change touches (a change to the
  sdk, the Makefile, `platform.pin` or the workflows touches all) and for each
  lints, tests and builds the image.
- `index.yml`: builds and verifies the index and uploads it as a run artifact.
- `release.yml`: tag `<app>/v<version>`; verification runs, publishing does not.

## License

Apache License 2.0 (see `LICENSE`); third-party components in each app's
`NOTICE`.
