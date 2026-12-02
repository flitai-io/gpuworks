# Acceptance tests

A gpuworks app for hardware acceptance of GPU nodes. Each check is one job of
the app, and one resident service `web` lists the runs of every check:

| Job | Check | Tool |
|---|---|---|
| `burn` | Loads every GPU visible to the container for a set time and **fails if any GPU computes a wrong result, dies, does no work or is reported FAULTY** | [gpu-burn](https://github.com/wilicc/gpu-burn) |
| `all-reduce` | Runs one collective (all-reduce by default) over every GPU visible to the container, on one node or as one rank of a run over several nodes, and **fails if nccl-tests fails or, with `CHECK` on, any result is wrong** | [nccl-tests](https://github.com/NVIDIA/nccl-tests) |

One image (`gpuworks/app-acceptance:0.2.0`) holds both tools and one binary,
`acceptance-app`, whose subcommands are `serve` (the viewer) and one per job.
Further checks are added as further jobs of the same app.

The app follows the [app format](../../docs/reference/app-format.md): it runs
with plain `docker compose`, and the platform runs the same `compose.yaml`.

## Run it without the platform

You need Docker with the NVIDIA Container Toolkit. In this directory:

```bash
docker compose build                       # build gpuworks/app-acceptance:0.2.0 from source
docker compose up -d                       # the viewer: http://127.0.0.1:8080/
docker compose run --rm burn               # burn every GPU for 600 s
DURATION=60 PRECISION=double docker compose run --rm burn
docker compose run --rm all-reduce         # all_reduce over every GPU, 8 B to 128 MiB
TEST=all_gather MAX_BYTES=1G docker compose run --rm all-reduce
docker compose down
```

`docker compose run --rm <job>` exits with the job's status (see
[exit codes](#exit-codes)); the tool's output is printed as it goes. Records
go to `./data`, which the viewer reads (`GPUWORKS_APP_DATA` moves it).

## Use it on the platform

The app is built in: install it once, then start either job from the app's
page or the API with the parameters below. The platform gives each run the
GPUs it asks for (all on the node, exclusively), sets the data directory, and
serves the viewer under the instance's entry. See
[running apps](../../docs/how-to/run-apps.md).

## Burn-in (`burn`)

### Parameters

Parameters are environment variables; compose substitutes the values you set
in the shell, and the platform fills them from its job form.

| Name | Type | Default | Meaning |
|---|---|---|---|
| `DURATION` | int, 10–604800 | `600` | Seconds to load the GPUs |
| `MEMORY_PERCENT` | int, 10–100 | `90` | Share of each GPU's free memory gpu-burn fills (`-m N%`) |
| `PRECISION` | `single` \| `double` | `single` | FP32 or FP64 matrix multiplication (`-d`) |

### What passes

gpu-burn prints a per-GPU verdict (`OK`/`FAULTY`) but always exits 0, so the
job reads its output instead. A GPU passes only if gpu-burn tested it, called
it `OK`, counted no faulty result over the whole run, its worker did not die
and it completed some work. The run passes only if every visible GPU passed
and gpu-burn exited 0. Reason codes of a failed run: `GPU_FAULTY`,
`GPU_ERRORS`, `GPU_DIED`, `GPU_NO_WORK`, `GPU_NOT_TESTED`,
`TOOL_EXIT_NONZERO`, `OUTPUT_INCOMPLETE` (no final report).

## Collective test (`all-reduce`)

### Parameters

| Name | Type | Default | Meaning |
|---|---|---|---|
| `TEST` | `all_reduce` \| `all_gather` \| `reduce_scatter` \| `broadcast` \| `reduce` \| `alltoall` \| `sendrecv` | `all_reduce` | The collective; runs `<TEST>_perf` |
| `MIN_BYTES` | size | `8` | Smallest message (`-b`) |
| `MAX_BYTES` | size | `128M` | Largest message (`-e`), at most `64G` and not below `MIN_BYTES` |
| `ITERS` | int, 1–10000 | `20` | Timed iterations per size (`-n`) |
| `CHECK` | bool | `true` | Verify every result (`-c 1`); `false` reports `N/A` |

A size is a whole number of bytes with an optional `K`, `M` or `G` (binary
units, as nccl-tests reads them). Sizes double between the two (`-f 2`), and
nccl-tests runs one process with `-g <number of visible GPUs>`.

### Shared memory

The job asks for a 1 GiB `/dev/shm` with `shm_size: 1g` (NCCL's shared-memory
transport needs more than the 64 MiB Docker gives by default), and plain
compose honours it too. If NCCL still fails to set up shared memory
(`Error while creating shared memory segment`), set `NCCL_SHM_DISABLE=1` in
the job's environment.

### What passes

The run passes when nccl-tests exited 0, no value was wrong (with `CHECK`),
and rank 0 printed the whole results table. Reason codes of a failed run:
`TOOL_EXIT_NONZERO`, `WRONG_VALUES`, `OUTPUT_INCOMPLETE` (the output ended
before the table did); of an error: `WORLD_INVALID` (an invalid rank
contract) besides the shared ones below.

### Several nodes

The job declares `nodes: {min: 1, max: 64}` and the host network, so one run
can span up to 64 nodes. On the platform you start a multi-node run from the
console or the API: the platform starts the job once per node, each owning
all the GPUs visible on its node, and sets the rank variables below for every
rank. nccl-tests is built without MPI and the processes meet through NCCL's
own bootstrap. Each process reads its place in the run from these environment
variables (they are not job parameters; `compose.yaml` passes them with the
defaults of a one-node run, so plain `docker compose run` is a one-node run):

| Variable | Meaning | Default in `compose.yaml` |
|---|---|---|
| `NNODES` | Number of nodes (processes). Unset or `1`: a one-node run | `1` |
| `NODE_RANK` | This node's rank, `0` to `NNODES-1` | `0` |
| `MASTER_ADDR` | Address of rank 0, reachable from every node | `127.0.0.1` |
| `MASTER_PORT` | Port rank 0 opens for the rendezvous | `29500` |

The job turns them into what nccl-tests reads: `NCCL_COMM_ID=MASTER_ADDR:MASTER_PORT`
(the same on every node), `NCCL_TESTS_COMM_NRANKS=NNODES`,
`NCCL_TESTS_COMM_RANK=NODE_RANK` and `NCCL_TESTS_COMM_LOCAL_RANK=0`. Every
node must see the same number of GPUs: the total rank count is nodes x GPUs
per node. On a one-node run it removes any `NCCL_COMM_ID` or
`NCCL_TESTS_COMM_*` from the environment.

Without the platform, drive two machines by hand: run the image on each with
the host network, starting rank 0 first (here `10.0.0.1` is machine A):

```bash
# machine A (rank 0)
docker run --rm --gpus all --network host --shm-size=1g -v "$PWD/data:/data" \
  -e NNODES=2 -e NODE_RANK=0 -e MASTER_ADDR=10.0.0.1 -e MASTER_PORT=29500 \
  gpuworks/app-acceptance:0.2.0 acceptance-app all-reduce
# machine B (rank 1)
docker run --rm --gpus all --network host --shm-size=1g -v "$PWD/data:/data" \
  -e NNODES=2 -e NODE_RANK=1 -e MASTER_ADDR=10.0.0.1 -e MASTER_PORT=29500 \
  gpuworks/app-acceptance:0.2.0 acceptance-app all-reduce
```

Add `-e NCCL_SOCKET_IFNAME=<interface>` (and the usual `NCCL_IB_*` settings)
when NCCL picks the wrong network. Without MPI, only rank 0 prints the
results table; the other ranks' records say so and carry their exit status.

## Exit codes

Both jobs end the same way. A value out of range is refused before the tool
starts.

| Exit code | Status | When |
|---|---|---|
| 0 | `passed` | The check passed (see each job's "What passes") |
| 1 | `failed` | The tool ran and found a problem, exited non-zero, or its output ended early |
| 2 | `error` | Invalid parameters (`PARAM_INVALID`), no supported GPU visible (`NO_ACCELERATOR`), the tool would not start (`TOOL_START_FAILED`), or the record could not be written (`RECORD_FAILED`) |
| 143 | `cancelled` | The job got SIGTERM (`docker stop`, Ctrl-C, or the platform cancelling it); the tool is stopped within 5 s |

The jobs use the GPUs the container was given (they honour
`CUDA_VISIBLE_DEVICES`) and never choose cards themselves. When no supported
accelerator is visible a job records an `error` run with `NO_ACCELERATOR` and
says what it found. Only NVIDIA GPUs are supported.

## Results

Each run (and in a multi-node run each rank) writes one directory under the
data directory, below the directory of its job, which is the record's kind:

```text
data/runs/burn/<UTC start time>-<random id>/
data/runs/all-reduce/<UTC start time>-<random id>/
  output.log    everything the tool printed, plus the job's own lines
  result.json   the record, written once at the end
```

`result.json` carries `app` (`acceptance`), `job` (the kind again), the
start and end time, duration, status with a reason code, the tool's exit code
and the parameters. A burn record adds, per GPU: index, model, UUID, passed,
gpu-burn's own verdict, faulty results, iterations, peak temperature and
Gflop/s. An all-reduce record adds the rank and world size, the visible GPUs,
the devices nccl-tests reported, and the results table: per size,
out-of-place and in-place time (µs), algbw and busbw (GB/s) and wrong elements
(`null` when unchecked), plus the out-of-bounds count and the average bus
bandwidth. It is written to a temporary file and renamed, so a reader never
sees half of it. A run directory without `result.json` is a run still going,
or one killed before it could write. Anything else below `runs/` (a kind no
job writes, a stray file) is passed over.

The viewer reads the same files. `/` lists the runs of every check, newest
first, with the check as a column; `/?kind=burn` or `/?kind=all-reduce` keeps
one. `/runs/<id>` shows one run with its check's own page (per-GPU results,
or the bandwidth table; ranks of a multi-node run are labelled `rank r / n`).
`/api/runs` (with the same optional `?kind=`) and `/api/runs/<id>` return
the same as JSON, each run with its `kind` and its `result.json` (`null`
while running). `/healthz` answers `ok`. On the platform these sit under the
entry's sub-path (`GPUWORKS_BASE_PATH`; `/healthz` also answers at the root),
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

`Dockerfile` builds gpu-burn at a pinned commit and nccl-tests v2.22.0
without MPI on the CUDA 12.8 devel image (machine code for compute
capability 7.0 through 12.0, PTX for newer), builds the app binary, and
copies all three onto the CUDA 12.8 runtime image, which carries NCCL. The
image needs a driver that supports CUDA 12 (R525 or newer).

## Licence

The app is part of gpuworks (Apache-2.0). The image contains:

- gpu-burn, Copyright (c) 2020, Ville Timonen, under the BSD 2-Clause
  licence; its licence text is installed at `/opt/gpu-burn/LICENSE`;
- nccl-tests, Copyright (c) 2016-2017, NVIDIA CORPORATION, under the BSD
  3-Clause licence; its licence text is installed at
  `/opt/nccl-tests/LICENSE.txt`.
