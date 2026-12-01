# evalscope_studio: the Eval Studio backend

This package mounts on the patched EvalScope service (it does not change upstream sources) and depends only on what
the image already has: Flask, Pydantic 2, PyYAML and requests. The HTTP contract is the Pydantic models in `schemas/`
(plus the modules next to the library code), exported for the front end as `contracts.schema.json`.

## Run

```bash
evalscope-studio serve --host 0.0.0.0 --port 9000 --outputs /data/outputs   # evalscope service + the studio
python -m evalscope_studio serve ...                                         # without the console script
```

`--outputs` is also written to `EVALSCOPE_OUTPUT_DIR` (before EvalScope is imported), so the classic task list, log,
stop and report endpoints and the studio see one outputs root. The environment variables are listed at the top of
`evalscope_studio/settings.py` (`EVALSCOPE_UI_DEFAULT`, `EVALSCOPE_STUDIO_DIR`, `EVALSCOPE_STUDIO_MAX_PARALLEL`,
`EVALSCOPE_STUDIO_SANDBOX_POOL`, `EVALSCOPE_STUDIO_SCORER_TIMEOUT`, `EVALSCOPE_STUDIO_STATIC_DIR`,
`EVALSCOPE_STUDIO_IMAGE_REVISION`, `EVALSCOPE_STUDIO_IMAGE`, `EVALSCOPE_STUDIO_BUNDLED_DATASETS`, `GPUWORKS_BASE_PATH`,
`GPUWORKS_IDENTITY_SECRET`). Before the app is built, `serve` seeds the datasets baked into the image into
`MODELSCOPE_CACHE` (`offline/bundle.py`).

Offline tools (see the app README, "Offline use"):

```bash
evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz   # cache pack for an air-gapped server
evalscope-studio bundle-datasets --lock ../datasets-bundled.lock.json --out /opt/evalscope/datasets-bundled  # image build
```

## Request entry and security headers

`mount()` wraps the whole WSGI app (classic service and studio) in `entry.EntryMiddleware` and adds
`security.install_security_headers`:

- **Base path** (`GPUWORKS_BASE_PATH`, `/` by default): `<base>/...` is served with `SCRIPT_NAME=<base>`, so routes,
  redirects and the two `index.html` rewrites (`ui.py`) all follow it; `<base>` redirects to `<base>/`; any other path
  is 404 except `/health`, which answers at the root too (the platform probes it there).
- **Identity** (`GPUWORKS_IDENTITY_SECRET`): when set, every request except `GET /health` must carry a valid, unexpired
  `X-GPUWorks-Identity` header signed with it (401 with code `identity.missing` / `identity.invalid` /
  `identity.expired` otherwise). The format is the platform's (`docs/reference/app-format.md`, "Identity header");
  `tests/test_entry.py` checks it against the platform's golden vector
  (`apps/internal/runkit/testdata/identity_golden.json`). Unset (off the platform) nothing is checked and the header is
  ignored.
- **Cross-origin writes**: POST/PUT/PATCH/DELETE that a browser marks as coming from another origin (`Sec-Fetch-Site`
  other than `same-origin`/`none`, or an `Origin` that is not the request's host) get 403 `entry.cross_origin`. This
  covers the classic and patch routes too, which have no custom-header guard of their own.
- **Headers**: every response gets `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin`, and loses the
  CORS headers upstream adds for every origin. The two app pages get a Content-Security-Policy that allows scripts from
  the app only; any other HTML, SVG or XML response (generated reports, Plotly charts, media files) gets
  `Content-Security-Policy: sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox allow-downloads`, so it
  runs in an opaque origin.

## Package layout

```
evalscope_studio/
├── cli.py  __main__.py         evalscope-studio serve / prepare-offline / bundle-datasets
├── offline/                    offline use: bundle.py (bundled dataset manifest, seeding at start), prepare.py (cache packs),
│                               build.py (lock file and image build)
├── app.py                      mount(app): blueprints, root redirect, classic page rewrite, security headers, request entry,
│                               library directory, library modules, scheduler
├── entry.py  security.py       base path, identity check, cross-origin writes; response headers
├── settings.py  context.py     environment variables; StudioContext (app.extensions['evalscope_studio'], current_ctx())
├── errors.py                   StudioError and the generic error codes
├── ids.py                      identifier shapes, name rules, now_iso()
├── platform.py                 default endpoint/key of the deployment, sandbox probe, dataset features (patched service.utils)
├── endpoint_service.py         endpoint validation, public view (no key), model list cache, ModelRef -> URL/key
├── openai_probe.py             /models and 1-token chat connectivity tests
├── netproxy.py                 per-endpoint proxy (follow the node / given / direct): route, 0600 credentials, httpx mounts
│                               in the evaluation child
├── hooks.py  library_b.py      contract between the task core and the library modules (LibraryProvider) and its wiring
├── references.py               who uses a library object (409 studio.in_use on delete)
├── suites/                     built-in evaluation suites builtin.yaml and derived fields (requires/estimate/available)
├── ui.py  ui_assets/           /studio/ static files (placeholder page without a build), classic-link.js fallback
├── api/                        Flask blueprint /api/v1/studio, one module per resource (discovered automatically)
│   ├── _bp.py                  blueprint, write guard (X-Studio-Client, Content-Type), unknown routes/405, error handlers
│   ├── _common.py              body()/respond()/paging/boolean and integer query parameters/require_revision()
│   └── info endpoints models catalog compile suites templates tasks
├── schemas/                    Pydantic contract models (one module per resource) + export.py (JSON Schema export)
├── store/                      file library: fs.py (atomic writes, exclusive create, safe_join, DirLock), collection.py
│                               (revisions), layout.py (VERSION/migrations), secrets.py (0600 keys)
├── preview/                    question preview and input lengths: units (spec -> units), render (EvalScope renders the
│                               requests in a child), tokenizers (/tokenize -> local tokenizer -> estimate), jobs, cache, stats
└── runner/                     compile.py (spec -> TaskConfig), builtin.py (built-in benchmark facts), creation.py (single and
                                batch task creation), taskstore.py (studio_task.json, status and restart rules), scheduler.py,
                                launch.py (keys), worker.py (child entry), views.py (summary/detail/progress)
```

## Wiring of the library modules (custom benchmarks, scoring, plugins, results)

The library modules (`benchmarks/`, `scoring/`, `plugins/`, `results/`, `api/{benchmarks,scoring,results,custom_routes}.py`,
`_compat.py`) talk to the core only through `_compat.py`. `library_b.install(ctx)` does all of the wiring in `mount()`
(before the blueprint is registered) and is skipped when the modules are absent:

| Direction | What | How |
|---|---|---|
| core -> library | `_compat.library_dir/outputs_dir/scorer_timeout` | this app's `Settings` |
| core -> library | hook `resolve_model(ref, api_keys)` | `endpoint_service.resolve` (the deployment's default key only for platform references; `per_run` without a key -> `task.api_key_required`), returns `{api_url, api_key, model, headers}` |
| core -> library | hooks `task_dir`, `read_task`, `list_tasks` | `runner.taskstore` records plus the derived `status` (including `interrupted`) |
| core -> library | hook `references_to(kind, id)` | `references.used_by` (templates/drafts + queued/starting/running/stopping tasks) |
| core -> library | routes, guard, error shape | `register_custom_routes(bp)` on the core blueprint; `X-Studio-Client`/Content-Type checked by `_bp.py` (`POST /benchmarks/uploads` is in `MULTIPART_ENDPOINTS`); a `_compat.StudioError` becomes the studio error shape field by field |
| library -> core | compile | `compile.py` calls `benchmark_entry` per benchmark and `judge_entry` per judge (`model_ref` resolved at start into `judge.models[].api_url/api_key`); `plugins_summary` feeds `/compile.plugins` |
| library -> core | snapshot/drift | task creation calls `build_snapshot(spec, <task>/studio_snapshot)`; the returned revisions go into `studio_task.json.snapshot`; the detail page calls `library_drift(snapshot)` |
| library -> core | child process | the worker calls `plugins.snapshot:load_plugins(snapshot_dir)` before `run_task` (every task) |
| library -> core | catalog and cleanup | custom entries of `/catalog/benchmarks` from `store.catalog_entries()`; `uploads.cleanup_expired(force=True)` at start and hourly |

The core calls go through `hooks.LibraryProvider` (one method per library function, see the head of `hooks.py`);
`library_b.BLibrary` adapts the library modules. `tests/fake_library.py` fakes the same contract, and
`tests/test_library_b.py` runs the real wiring when the modules are present (including end-to-end evaluations and
resumes in spawn children).

A new resource module: add a module not starting with `_` under `api/`; `api/_bp.load_routes()` imports it. Contract
models subclass `schemas.base.StudioModel` in `schemas/` or next to the module (the exporter scans the Pydantic models
under `benchmarks/scoring/results/plugins`).

## Contract export (types for the front end)

```bash
python -m evalscope_studio.schemas.export > ../studio/src/api/generated/contracts.schema.json
python -m evalscope_studio.schemas.export --check ../studio/src/api/generated/contracts.schema.json   # drift check
```

One JSON Schema document; every `StudioModel` subclass is exported under `$defs` by class name (`Page<T>` is defined by
the front end). The schema describes **responses**: a field with a default is always present in a response, so it is
required in the schema (`json_schema_serialization_defaults_required`); models used only as request bodies subclass
`StudioRequest`, whose defaulted fields may be omitted. `src/api/types.ts` in the front end re-exports the generated
types under their names; the image build guards both halves with `export --check` (models -> schema) and the front
end's `npm run drift:ts` (schema -> TypeScript).

## Tests

They need an environment that imports the patched EvalScope 1.14, i.e. the image itself (the image build's `test`
stage runs them the same way). From the repository root:

```bash
docker run --rm -v "$PWD/apps":/apps -w /apps/evalscope/studio_service gpuworks/app-evalscope:1.14.0-r7 \
    sh -c 'pip install -q pytest && python -m pytest -q -p no:cacheprovider tests'
```

The mounted sources take precedence over the `evalscope_studio` installed in the image. `tests/test_entry.py` finds the
platform's identity golden vector at `../internal/runkit/testdata/identity_golden.json` from the repository (or at
`../identity_golden.json`, where the image build puts it). With the front-end directory next to it,
`test_contract.py` also checks the committed `contracts.schema.json`.
