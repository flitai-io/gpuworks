# Hello: the example app

The app the tutorial [Build and package your first app](../../../docs-en/tutorials/build-an-app.md)
builds step by step. It is not a built-in app: the server does not ship it, you
build its image and import its `compose.yaml` yourself.

- **`web`**, the resident service: a page listing the job's results from the
  instance's data directory, showing who is signed in (from the signed
  `X-GPUWorks-Identity` header), working below `GPUWORKS_BASE_PATH`. It also
  offers the API `runs` (`GET /api/runs`, `GET /api/runs/<id>`) and the page
  `run` (`/run?id=<run>`) to other apps.
- **`greet`**, a job: prints `GREETING` once a second for `DURATION` seconds and
  writes `runs/<id>.json`. On the platform it takes one idle GPU
  (`gpus.min: 1`); it does no GPU work and also runs without one under plain
  compose, recording the NVIDIA device nodes it sees. The exit code is the verdict: `0`
  passed, `1` failed (`FAIL=true`), `2` bad parameters, `143` canceled by
  SIGTERM.

Everything is one Go file using the standard library only (`main.go`), built
into an image from `scratch`.

## Run it without the platform

```bash
docker compose build                     # builds gpuworks-example/hello:0.1.0
docker compose up -d                     # the page: http://127.0.0.1:8080/
docker compose run --rm greet            # run the job with its defaults
GREETING=bonjour DURATION=3 FAIL=true docker compose run --rm greet; echo $?
docker compose down
```

Results land in `./data/runs/`, written by the container as root; remove them
with `docker run --rm -v "$PWD:/app" busybox rm -rf /app/data`.

To give the job this machine's NVIDIA GPUs (needs the NVIDIA Container
Toolkit), add the override file, which the platform never reads:

```bash
docker compose -f compose.yaml -f compose.gpu.yaml run --rm greet
```

## Parameters

| Name | Type | Default | Meaning |
|---|---|---|---|
| `GREETING` | string | `hello` | What to print each second |
| `DURATION` | int, 1–3600 | `10` | How many seconds to run |
| `FAIL` | bool | `false` | Fail the run on purpose (exit 1) |

## On the platform

Import `compose.yaml` (console: Apps → Import app; or
`POST /api/v1/app-catalog`), create an instance on a storage, open it, and run
the job from the instance's Jobs tab. The image must be pullable by the node,
or already present in its container runtime. `gpuworks app lint .` checks the
file without a server.

## Tests

```bash
go test ./apps/examples/hello/
```

They check the identity verifier against the shared golden vectors, routing
below a base path, the job's exit codes and results, and that `compose.yaml`
passes the platform's reader with the parameters the binary reads.
