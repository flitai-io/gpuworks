# EvalScope model evaluation

A first-party GPUWorks app: [EvalScope](https://github.com/modelscope/evalscope) 1.14 with a small set of patches, plus
**Eval Studio**, our own guided web interface and API for it. It evaluates deployed or external OpenAI-compatible
models on built-in benchmarks, your own datasets and LLM judges. The platform runs it as an app (one resident service,
no jobs): it gives the app its model gateway, a code sandbox and data directories, and opens its web pages.

| Path | What |
|---|---|
| `compose.yaml` | The app file ([app format](../../docs/reference/app-format.md), schema 2) |
| `Dockerfile`, `build.sh` | The image `gpuworks/app-evalscope:<evalscope version>-r<N>` |
| `patches/` | Patches on upstream EvalScope (service and classic web UI) |
| `studio/` | Eval Studio front end (React, Vite, antd), [README](studio/README.md) |
| `studio_service/` | Eval Studio backend, Python package `evalscope_studio` (`evalscope-studio` command), [README](studio_service/README.md) |
| `datasets-bundled.lock.json` | The small datasets baked into the image, pinned file by file |
| `NOTICE` | What the image changes in EvalScope; shipped in the image under `/usr/share/doc/evalscope/` |
| `spec_test.go` | Holds `compose.yaml` to the platform's reader |

## Run it without the platform

```bash
cd apps/evalscope
docker compose up -d          # http://127.0.0.1:9000/ (redirects to /studio/); data in ./data
docker compose down
```

Every platform variable in `compose.yaml` has a default, so this runs the same container the platform runs: web
port 9000 on `127.0.0.1`, data under `./data/app` (shared library, dataset cache, custom datasets) and `./data/instance`
(outputs), no model gateway (add an endpoint in Eval Studio, or set `GPUWORKS_GATEWAY_URL` and
`GPUWORKS_GATEWAY_KEY` to an OpenAI-compatible `/v1` endpoint and its key), no identity check. Code benchmarks need a
Docker API for their sandbox containers; the platform provides one, plain compose does not (those benchmarks report the
sandbox as unavailable).

To serve it below a path, as the platform does for an instance granted `console_origin`, set the base path; a reverse proxy in front must
forward the path unchanged (not strip the prefix):

```bash
GPUWORKS_BASE_PATH=/app/evalscope docker compose up -d   # http://127.0.0.1:9000/app/evalscope/
```

## Run it on the platform

Install the app from this `compose.yaml` (console: Apps > Import app, or `POST /api/v1/app-catalog`; see
[Install apps and run instances](../../docs/how-to/run-apps.md)) and create an instance on a node with a container
runtime and a storage for its data. The instance's two views are Eval Studio (`/studio/`, the default) and the classic
EvalScope UI (`/dashboard`).

- **Granted `console_origin`** (as the built-in app is): the app declares `web.base_path: true`, so the platform opens
  it on the console's own origin at `/app/<instance name>/`, starting it with `GPUWORKS_BASE_PATH=/app/<instance name>`.
- **Not granted `console_origin`**: the platform opens it on an entry port of its own, at the root
  (`GPUWORKS_BASE_PATH=/`). This needs `apps_listen` in server.yaml.

The platform sets `GPUWORKS_GATEWAY_URL`/`GPUWORKS_GATEWAY_KEY` (the compose file passes them on as EvalScope's
default endpoint and key, so the deployed models are listed and preselected), `GPUWORKS_WEB_HOST`/`GPUWORKS_WEB_PORT`,
`GPUWORKS_IDENTITY_SECRET` and the data directories, and probes `GET /health`.

## Base path

The whole app, both UIs and every API, works at the root and below `GPUWORKS_BASE_PATH`:

- `evalscope_studio.entry.EntryMiddleware` wraps the WSGI app: `<base>/...` is served with `SCRIPT_NAME=<base>`;
  `<base>` redirects to `<base>/`; `<base>/` redirects to `<base>/studio/`; any other path answers 404, except
  `/health`, which also answers at the root (the platform probes it there).
- Both front ends are built with relative asset URLs. When the service serves either `index.html`, it points
  `./assets/...` at `<base>/studio/assets/...` (Eval Studio) or `<base>/assets/...` (classic UI) and adds
  `<meta name="evalscope-base-path" content="<base>">`.
- Eval Studio (`studio/src/basePath.ts`) and the classic UI (patch 0007, `web/src/lib/basePath.ts`) read that tag:
  router basename, API requests, uploads, downloads, report and chart frames, media files and the links between the
  two UIs all go below the base. The classic UI's "Eval Studio" button finds the base from its own script URL.
- Nothing in the app uses WebSockets or server-sent events; progress is polled over the same API paths.

## Identity and cross-origin requests

On the platform every forwarded request carries `X-GPUWorks-Identity`, signed with the instance's
`GPUWORKS_IDENTITY_SECRET` ([format](../../docs/reference/app-format.md#身份头)). When the secret is set, the app
verifies the header on **every** request except `GET /health` (constant-time HMAC check, then expiry) and answers 401
otherwise (`identity.missing`, `identity.invalid`, `identity.expired`). So only requests that came through the
platform's entry, for a logged-in administrator, reach the app, even from a process on the node that can reach the
web port. With the secret empty (off the platform) the app runs open and ignores the header. The verifier is
`evalscope_studio/entry.py`, tested against the platform's golden vector
(`apps/internal/runkit/testdata/identity_golden.json`).

State-changing requests are also refused (403 `entry.cross_origin`) when a browser marks them as coming from another
origin: `Sec-Fetch-Site` other than `same-origin`/`none`, or, without it, an `Origin` whose host is not the request's
`Host`. Why this matters even though the platform authenticates: the console session cookie is `HttpOnly`, `Path=/` and
`SameSite=Lax`. `Lax` keeps it off cross-site POSTs, fetches and frames, but "site" ignores ports and subdomains:
another page on the same host, for example an untrusted app on its own entry port, is *same-site*, and a form it posts
to `/app/evalscope/...` would carry the console cookie. The origin check stops those; Eval Studio's own API in addition
requires `X-Studio-Client: 1` and a JSON or multipart body on writes, and the app strips the CORS headers upstream adds
for every origin, so a cross-origin script cannot pass a preflight. Requests without `Sec-Fetch-Site` and `Origin`
(curl, scripts) are not browsers acting for someone else and pass this check (the identity check still applies).

## Security notes

In path mode the app's pages share the console's origin: script running in them could act as the administrator. What
the app does about content it does not control:

- **App pages** (both `index.html`) get `Content-Security-Policy: default-src 'self'; script-src 'self'; ...;
  frame-ancestors 'self'`: no inline or third-party script runs in them. The classic UI's inline theme script moved to
  a file (patch 0007) for this.
- **Generated HTML** (evaluation and perf reports, Plotly charts) and any HTML, SVG or XML served from disk (media
  files of predictions) get `Content-Security-Policy: sandbox allow-scripts allow-popups
  allow-popups-to-escape-sandbox allow-downloads` and `X-Content-Type-Options: nosniff`, whether opened in a tab or a
  frame. Their scripts still run (charts need them) but in an opaque origin, without the console's cookies or storage
  and without forms. This matters: upstream renders reports with Jinja autoescaping off, so a model name, benchmark
  description or judge output can inject markup into `report.html`. The classic UI's frames no longer grant
  `allow-same-origin` either.
- **Rendered text**: Eval Studio renders model output, dataset rows, file names and errors as React text (no
  `dangerouslySetInnerHTML`, no markdown HTML); its charts use canvas and the default, escaping tooltips. The classic
  UI renders markdown without raw HTML; patch 0007 makes its link and image URLs go through react-markdown's default
  filter (plus inline `data:image/`), so `javascript:` links are dropped.
- **Report viewer** (classic `/viewer?url=`): only same-origin report and perf API paths, checked after URL parsing,
  with `..` and encoded separators refused (patch 0007).
- **Uploads**: dataset uploads and cache packs are checked by the patched service (names `[A-Za-z0-9._-]`, archives
  without absolute paths, `..`, links or devices, size and entry limits, no symlinked targets); Eval Studio's benchmark
  files are limited to jsonl/csv/tsv/json, stored under validated names and downloaded as attachments.
- **Task ids**: `.` and `..` are no longer accepted as a task id by the classic endpoints (patch 0007).

Judged acceptable, and why:

- Upstream's `root_path` query parameter lets the report endpoints read any directory of the container, and
  `/api/v1/reports/media/file` serves any media-typed file by absolute path. Both are read-only, inside the container,
  for a verified administrator; active types among them are sandboxed as above.
- Dataset cache packs may contain any file under the cache directory; this is the import feature's purpose, and a
  planted HTML or SVG file is served sandboxed.
- Python scoring functions run as the service user (dry runs in a resource-limited child process, evaluations inside
  the evaluation process); whoever can open the app can run code in its container, as with the code sandbox. That is
  the trust the platform's entry already requires (administrators only).
- CSV exports are not escaped against spreadsheet formulas (a value such as `-0.5` must stay a number).

## The image

`gpuworks/app-evalscope:<EvalScope version>-r<N>` (not a runner image, so it is named on its own; the tag keeps the
upstream version). It is PyPI's `evalscope[service,perf,ifeval,ifbench,sandbox]` (no torch) with the patched
`evalscope/service/` and a rebuilt `evalscope/web/dist/` swapped in, plus `evalscope_studio` with Eval Studio's built
front end, NLTK `punkt_tab` (BLEU, IFEval and IFBench work offline) and about 14 MB of bundled datasets. It contains no
node toolchain. Dependencies resolve at build time except `openai`, held below 3 (openai 3 moved to `httpx2`, which
bypasses the per-endpoint proxy routes Eval Studio installs; the studio's real-evaluation tests catch it). `evalscope service` starts the service with Eval Studio mounted (patch 0006 and
`EVALSCOPE_SERVICE_RUNNER=evalscope_studio.cli:run_service`); `evalscope-studio serve` does the same.

The patches only add: every page, field, endpoint and CLI of upstream stays as it is, user input always wins over
defaults, and with none of the variables set the service behaves as upstream (tests cover it). They are generic
(configured by environment variables, no platform names) so that they can go upstream.

| Patch | Changes |
|---|---|
| `0001-service-defaults-async-tasks` | Service: deployment defaults (`EVALSCOPE_DEFAULT_API_URL`/`_API_KEY`, `GET /api/v1/service/defaults`; the key is never sent to the browser and only attached to the default endpoint), background submission (`POST /api/v1/{eval,perf}/invoke/async`, `GET .../result`), task list and resume (`GET /api/v1/service/tasks`, `POST /api/v1/eval/resume/invoke/async`) |
| `0002-web-defaults-async-tasks` | Classic UI for the above: model dropdown, prefilled endpoint, asynchronous submission, running and interrupted tasks with one-click resume |
| `0003-judge-model-defaults` | Judge model block in the evaluation form (`TaskConfig.judge`), judge models get the same defaults |
| `0004-datasets-long-tasks-service` | Custom datasets (`EVALSCOPE_CUSTOM_DATASET_DIR`, `/api/v1/datasets/custom`: list, upload with row-by-row validation, preview, delete), dataset cache listing and import (`EVALSCOPE_DATASET_CACHE_IMPORT`, `/api/v1/datasets/cache`), offline check (`EVALSCOPE_DATASETS_OFFLINE=1|auto`), form defaults (`EVALSCOPE_DEFAULT_TIMEOUT`, `EVALSCOPE_DEFAULT_MAX_TOKENS`), activity of running tasks |
| `0005-datasets-long-tasks-web` | Classic UI for 0004, plus "disable thinking", long-run hints, `?lang=`, a single model preselected |
| `0006-service-runner-hook` | `evalscope service` hands over to `EVALSCOPE_SERVICE_RUNNER=<module>:<function>` when set (falls back to upstream if it does not import) |
| `0007-base-path-and-safe-urls` | Classic UI below a base path (relative build, router basename, API/frame/media URLs), theme script moved out of `index.html`, safe markdown URLs, strict report-viewer URLs, frames without `allow-same-origin`; service: `.`/`..` refused as task ids |

Revisions of 1.14.0: `r1` 0001–0002; `r2` + 0003; `r3` + 0004–0005; `r4` + Eval Studio, the ifeval/ifbench/sandbox
extras and `punkt_tab`; `r5` + offline use (`prepare-offline`, bundled datasets); `r6` + fixes from a UI walkthrough;
`r7` + 0007 and Eval Studio's request entry (base path, identity, cross-origin writes, security headers); from `r7` on
the image is `gpuworks/app-evalscope` (earlier revisions were published as `gpuworks/evalscope`). The time zone follows
`TZ=<Area/City>` (the base image ships `tzdata`).

## Build

```bash
cd apps/evalscope
./build.sh 1.14.0 gpuworks/app-evalscope:1.14.0-r7

# Without GitHub (upstream source and punkt_tab.zip from local files) and with mirrors:
EVALSCOPE_SRC=/path/to/evalscope-1.14.0.tar.gz NLTK_PUNKT_TAB=/path/to/punkt_tab.zip \
PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple NPM_REGISTRY=https://registry.npmmirror.com \
./build.sh 1.14.0 gpuworks/app-evalscope:1.14.0-r7

# Without ModelScope: the bundled datasets from a prepared copy (a directory holding datasets/, or a
# prepare-offline pack); either way every file is checked against datasets-bundled.lock.json.
EVALSCOPE_DATASETS_SOURCE=/path/to/evalscope-datasets.tar.gz ./build.sh 1.14.0 gpuworks/app-evalscope:1.14.0-r7
```

`build.sh` puts the upstream source of tag `v<version>` (GitHub archive by default), `punkt_tab.zip` (sha256 pinned),
the patches, `studio/` and `studio_service/` (without `node_modules` or build output), the lock file and the platform's
identity golden vector into a temporary build context, builds and runs the `test` stage, then the final image. Other
variables are documented at the top of the script (`EVALSCOPE_SRC_URL`, `PYTHON_IMAGE`, `NODE_IMAGE`,
`IMAGE_REVISION`, `BUILDER`, `SKIP_TESTS`, `PUSH`, `EXTRA_TAGS`). The build needs GitHub (or the two local files), PyPI,
the npm registry, Docker Hub (`python:3.12-slim`, `node:22-bookworm`) and ModelScope (or a local dataset copy).

`Dockerfile` stages:

1. `source`: unpack the upstream source, check `evalscope/version.py`, `git apply patches/*.patch`;
2. `web`: classic UI `npm ci`, lint, vitest, drift checks, `npm run build`;
3. `studio-web`: Eval Studio `npm ci`, lint, typecheck, vitest, `drift:ts` (schema -> TypeScript), `npm run build`;
4. `runtime-base`: `pip install 'evalscope[service,perf,ifeval,ifbench,sandbox]==<version>'`, `tzdata`, `punkt_tab`;
   check that the installed `evalscope/service` equals the tag source byte for byte, then swap in the patched service
   and the rebuilt `web/dist`; `pip install --no-deps` the studio package with its front end in `static/`;
5. `bundled-datasets`: `evalscope-studio bundle-datasets` fetches the datasets of the lock (from `datasets-source/` or
   ModelScope) and checks every file;
6. `runtime`: `runtime-base` plus the read-only bundled datasets;
7. `test`: upstream service tests, the patches' tests, the studio's pytest suite and contract check, and smoke tests
   of the installed packages at the root and below a base path.

A patch that no longer applies fails in `source`; a wheel that differs from the tag source fails in `runtime-base`.

## Offline use

- `evalscope-studio prepare-offline` builds a dataset cache pack on a machine that reaches ModelScope:

  ```bash
  docker run --rm -v "$PWD:/out" gpuworks/app-evalscope:1.14.0-r7 \
    evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz
  ```

  Arguments are benchmark names and `--suite` (Eval Studio's built-in suites: `quick-checkup`, `chinese`, `math`,
  `knowledge`, `instruction`, `code`, a unique prefix, or `all`). The report lists every benchmark as `included`,
  `bundled` (already in the image), `unsupported` (no ModelScope dataset, or only on Hugging Face, or not public) or
  `failed`. Import the pack in Eval Studio (Datasets > Built-in benchmarks & cache > Import) or
  `POST /api/v1/datasets/cache`. Where a dataset is missing, Eval Studio shows this command filled in.
- The image bundles the datasets of `datasets-bundled.lock.json` (gsm8k, arc, ifeval, ifbench, math_500, aime25,
  humaneval, ceval, cmmlu; about 14 MB, enough for the quick check-up suite). At start the service copies the
  snapshots missing from `MODELSCOPE_CACHE` into it (atomically, never over existing data; a read-only cache is only
  reported in `GET /api/v1/studio/info`). ModelScope's `dataset_infos.json` files that the installed `datasets` cannot
  parse are left out (they break offline loading). To change the bundle, run
  `evalscope-studio bundle-datasets --lock datasets-bundled.lock.json --out /tmp/b --write-lock <benchmark...>` in an
  image that reaches ModelScope and review the lock diff.

## Tests

None of these run in `make test` (they need Node and the image's Python environment, which the Go test suite does not
have); the image build runs all of them. `go test ./apps/evalscope/ ./internal/appspec/` checks the compose file.

```bash
# Eval Studio front end (Node 22+)
cd apps/evalscope/studio
npm ci
npm run lint && npm run typecheck && npm test && npm run drift:ts && npm run build

# Eval Studio backend: in the image, with the sources mounted (from the repository root)
docker run --rm -v "$PWD/apps":/apps -w /apps/evalscope/studio_service gpuworks/app-evalscope:1.14.0-r7 \
  sh -c 'pip install -q pytest && python -m pytest -q -p no:cacheprovider tests'

# The classic UI and the patched service: the image build's web and test stages
cd apps/evalscope && ./build.sh 1.14.0 gpuworks/app-evalscope:1.14.0-r7
```

## Updating to a new upstream version

Only PyPI releases are followed, one build per version.

1. Take the new tag's source and make it a git repository (`git init && git add -A && git commit -m upstream`).
2. `git apply --3way patches/*.patch` and resolve conflicts (redo a change by the table above when upstream moved a
   lot).
3. In `evalscope/web`: `npm ci`, `PYTHON=<python that imports evalscope> npm run contracts:generate`, then
   `npm run lint && npm test && npm run drift && npm run build`; for the service
   `python -m pytest tests/service tests/report/test_report_endpoints.py`.
4. Export the patches again, each on top of the previous ones: `git diff --cached -- evalscope/service tests` for
   0001, 0004 and 0006; `git diff --cached -- evalscope/web` for 0002 and 0005;
   `git diff --cached -- evalscope/service evalscope/web tests` for 0003 and 0007.
5. `./build.sh <new version> gpuworks/app-evalscope:<new version>-r1`.

## Licences

EvalScope is Apache-2.0 (Copyright Alibaba, Inc. and its affiliates); the image ships its `LICENSE`, `NOTICE` (what is
modified) and the patches under `/usr/share/doc/evalscope/`. The NLTK `punkt_tab` data is included unmodified under the
terms of [nltk_data](https://github.com/nltk/nltk_data). The bundled datasets keep their own licences (their snapshots
include the upstream READMEs).
