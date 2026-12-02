# GPU burn-in

A gpuworks app that stress-tests GPUs. Its job `burn` loads every GPU visible
to the container with [gpu-burn](https://github.com/wilicc/gpu-burn) for a set
time and **fails the run if any GPU computes a wrong result, dies, does no work
or is reported FAULTY**. Its resident service `web` lists past runs with
per-GPU results and the end of each run's output.

The app follows the [app format](../../docs/reference/app-format.md): it runs
with plain `docker compose`, and the platform runs the same `compose.yaml`.

## Run it without the platform

You need Docker with the NVIDIA Container Toolkit. In this directory:

```bash
docker compose build                                 # build gpuworks/app-gpu-burn:0.1.0 from source
docker compose up -d                                 # the viewer: http://127.0.0.1:8080/
docker compose run --rm burn                         # burn every GPU for 600 s
DURATION=60 PRECISION=double docker compose run --rm burn
docker compose down
```

`docker compose run --rm burn` exits with the job's status: `0` when every GPU
passed, non-zero otherwise. The progress of the run is printed as it goes.

## Parameters

Parameters are environment variables; compose substitutes the values you set
in the shell, and the platform fills them from its job form.

| Name | Type | Default | Meaning |
|---|---|---|---|
| `DURATION` | int, 10–604800 | `600` | Seconds to load the GPUs |
| `MEMORY_PERCENT` | int, 10–100 | `90` | Share of each GPU's free memory gpu-burn fills (`-m N%`) |
| `PRECISION` | `single` \| `double` | `single` | FP32 or FP64 matrix multiplication (`-d`) |

A value out of range is refused before gpu-burn starts; the run is recorded
with status `error`.

## What passes and what fails

gpu-burn prints a per-GPU verdict (`OK`/`FAULTY`) but always exits 0, so the
job reads its output instead. A GPU passes only if gpu-burn tested it, called
it `OK`, counted no faulty result over the whole run, its worker did not die
and it completed some work. The run passes only if every visible GPU passed and
gpu-burn exited 0.

| Exit code | Status | When |
|---|---|---|
| 0 | `passed` | Every GPU passed |
| 1 | `failed` | A GPU failed, gpu-burn exited non-zero, or its output ended without the final report |
| 2 | `error` | Invalid parameters, no supported GPU visible, gpu-burn would not start, or the record could not be written |
| 143 | `cancelled` | The job got SIGTERM (`docker stop`, Ctrl-C, or the platform cancelling it); gpu-burn is stopped within 5 s |

The job uses the GPUs the container was given (it honours
`CUDA_VISIBLE_DEVICES`) and never chooses cards itself. When no supported
accelerator is visible it fails with `NO_ACCELERATOR` and says what it found.
Only NVIDIA GPUs are supported.

## Results

Each run writes one directory under the data directory (`./data` without the
platform):

```text
data/runs/<UTC start time>-<random id>/
  output.log    everything gpu-burn printed, plus the job's own lines
  result.json   the record, written once at the end
```

`result.json` holds the start and end time, duration, parameters, status with
a reason code (`GPU_FAULTY`, `GPU_ERRORS`, `GPU_DIED`, `GPU_NO_WORK`,
`GPU_NOT_TESTED`, `TOOL_EXIT_NONZERO`, `OUTPUT_INCOMPLETE`, `PARAM_INVALID`,
`NO_ACCELERATOR`, `CANCELLED`, ...) and, per GPU: index, model, UUID, passed,
gpu-burn's own verdict, faulty results, iterations, peak temperature and
Gflop/s. It is written to a temporary file and renamed, so a reader never sees
half of it. A run directory without `result.json` is a run still going, or one
killed before it could write.

The viewer reads the same files: `/` lists runs, `/runs/<id>` shows one, and
`/api/runs` and `/api/runs/<id>` return them as JSON; `/healthz` answers `ok`.
On the platform these sit under the entry's sub-path (`GPUWORKS_BASE_PATH`),
and every request but `/healthz` must carry the platform's identity header
(`GPUWORKS_IDENTITY_SECRET` set; without it, off the platform, nothing is
checked).

## Offered to other apps

The resident service declares what other apps may use through the platform
([calling another app](../../docs/how-to/run-apps.md#调用另一个应用)):

- the API `runs` (`/api/runs`, `GET` and `HEAD`): another app calls
  `$GPUWORKS_APPS_URL/<instance>/api/runs` and `.../api/runs/<id>` and gets the
  JSON above;
- the page `run` (`/run`, parameter `id`): the console opens
  `/apps/open/<instance>/run?id=<run id>` at that run's page.

## Image

`Dockerfile` builds gpu-burn from source at a pinned commit on the CUDA 12.8
devel image (machine code for compute capability 7.0 through 12.0, PTX for
newer), builds the app binary, and copies both onto the CUDA 12.8 runtime
image. The image needs a driver that supports CUDA 12 (R525 or newer).

## Licence

The app is part of gpuworks (Apache-2.0). The image contains gpu-burn,
Copyright (c) 2020, Ville Timonen, under the BSD 2-Clause licence; its licence
text is installed at `/opt/gpu-burn/LICENSE`.
