# Communication test

A gpuworks app that measures collective communication between GPUs with
[nccl-tests](https://github.com/NVIDIA/nccl-tests). Its job `all-reduce` runs
one collective (all-reduce by default) over every GPU visible to the
container, with message sizes doubling from `MIN_BYTES` to `MAX_BYTES`, and
**fails the run if nccl-tests fails or, with `CHECK` on, any result is wrong**.
It runs on one node, or as one rank of a run over several nodes. Its resident
service `web` lists past runs with their bandwidth tables.

The app follows the [app format](../../docs/reference/app-format.md): it runs
with plain `docker compose`, and the platform runs the same `compose.yaml`.

## Run it without the platform

You need Docker with the NVIDIA Container Toolkit. In this directory:

```bash
docker compose build                                    # build gpuworks/app-comm-test:0.1.0 from source
docker compose up -d                                    # the viewer: http://127.0.0.1:8081/
docker compose run --rm all-reduce                      # all_reduce over every GPU, 8 B to 128 MiB
TEST=all_gather MAX_BYTES=1G docker compose run --rm all-reduce
docker compose down
```

`docker compose run --rm all-reduce` exits with the job's status: `0` when the
test passed, non-zero otherwise. nccl-tests' table is printed as it goes.

The job asks for a 1 GiB `/dev/shm` with `shm_size: 1g` (NCCL's
shared-memory transport needs more than the 64 MiB Docker gives by default),
and plain compose honours it too. If NCCL still fails to set up shared memory
(`Error while creating shared memory segment`), set `NCCL_SHM_DISABLE=1` in
the job's environment.

## Parameters

| Name | Type | Default | Meaning |
|---|---|---|---|
| `TEST` | `all_reduce` \| `all_gather` \| `reduce_scatter` \| `broadcast` \| `reduce` \| `alltoall` \| `sendrecv` | `all_reduce` | The collective; runs `<TEST>_perf` |
| `MIN_BYTES` | size | `8` | Smallest message (`-b`) |
| `MAX_BYTES` | size | `128M` | Largest message (`-e`), at most `64G` and not below `MIN_BYTES` |
| `ITERS` | int, 1–10000 | `20` | Timed iterations per size (`-n`) |
| `CHECK` | bool | `true` | Verify every result (`-c 1`); `false` reports `N/A` |

A size is a whole number of bytes with an optional `K`, `M` or `G` (binary
units, as nccl-tests reads them). Sizes double between the two (`-f 2`), and
nccl-tests runs one process with `-g <number of visible GPUs>`. Values out of
range are refused before nccl-tests starts; the run is recorded with status
`error`.

## Several nodes

The job declares `nodes: {min: 1, max: 64}`, so one run can span up to 64
nodes. On the platform you start a multi-node run from the console or the API:
the platform starts the job once per node, each owning all the GPUs visible on
its node, and sets the rank variables below for every rank. nccl-tests is built
without MPI and the processes meet through NCCL's own bootstrap. Each process
reads its place in the run from these environment variables (they are not job
parameters; `compose.yaml` passes them with the defaults of a one-node run, so
plain `docker compose run` is a one-node run):

| Variable | Meaning | Default in `compose.yaml` |
|---|---|---|
| `NNODES` | Number of nodes (processes). Unset or `1`: a one-node run | `1` |
| `NODE_RANK` | This node's rank, `0` to `NNODES-1` | `0` |
| `MASTER_ADDR` | Address of rank 0, reachable from every node | `127.0.0.1` |
| `MASTER_PORT` | Port rank 0 opens for the rendezvous | `29500` |

The job turns them into what nccl-tests reads: `NCCL_COMM_ID=MASTER_ADDR:MASTER_PORT`
(the same on every node), `NCCL_TESTS_COMM_NRANKS=NNODES`,
`NCCL_TESTS_COMM_RANK=NODE_RANK` and `NCCL_TESTS_COMM_LOCAL_RANK=0`. Every node
must see the same number of GPUs: the total rank count is nodes x GPUs per
node. On a one-node run it removes any `NCCL_COMM_ID` or `NCCL_TESTS_COMM_*`
from the environment.

Without the platform, drive two machines by hand: run the image on each with the host network,
starting rank 0 first (here `10.0.0.1` is machine A):

```bash
# machine A (rank 0)
docker run --rm --gpus all --network host --shm-size=1g -v "$PWD/data:/data" \
  -e NNODES=2 -e NODE_RANK=0 -e MASTER_ADDR=10.0.0.1 -e MASTER_PORT=29500 \
  gpuworks/app-comm-test:0.1.0 comm-test-app all-reduce
# machine B (rank 1)
docker run --rm --gpus all --network host --shm-size=1g -v "$PWD/data:/data" \
  -e NNODES=2 -e NODE_RANK=1 -e MASTER_ADDR=10.0.0.1 -e MASTER_PORT=29500 \
  gpuworks/app-comm-test:0.1.0 comm-test-app all-reduce
```

Add `-e NCCL_SOCKET_IFNAME=<interface>` (and the usual `NCCL_IB_*` settings)
when NCCL picks the wrong network. Without MPI, only rank 0 prints the results
table; the other ranks' records say so and carry their exit status.

## What passes and what fails

| Exit code | Status | When |
|---|---|---|
| 0 | `passed` | nccl-tests exited 0, no wrong value (with `CHECK`), and rank 0 printed the whole table |
| 1 | `failed` | nccl-tests exited non-zero (`TOOL_EXIT_NONZERO`), a result was wrong (`WRONG_VALUES`), or the output ended before the table did (`OUTPUT_INCOMPLETE`) |
| 2 | `error` | Invalid parameters (`PARAM_INVALID`), an invalid rank contract (`WORLD_INVALID`), no supported GPU visible (`NO_ACCELERATOR`), or nccl-tests would not start |
| 143 | `cancelled` | The job got SIGTERM; nccl-tests is stopped within 5 s |

The job uses the GPUs the container was given (it honours
`CUDA_VISIBLE_DEVICES`) and never chooses cards itself. Only NVIDIA GPUs are
supported.

## Results

Each run, and in a multi-node run each rank, writes one directory under the
data directory (`./data` without the platform):

```text
data/runs/<UTC start time>-<random id>/
  output.log    everything nccl-tests printed, plus the job's own lines
  result.json   the record, written once at the end
```

`result.json` holds the times, parameters, status and reason, the rank and
world size, the visible GPUs, the devices nccl-tests reported, and the results
table: per size, out-of-place and in-place time (µs), algbw and busbw (GB/s)
and wrong elements (`null` when unchecked), plus the out-of-bounds count and
the average bus bandwidth. It is written to a temporary file and renamed, so a
reader never sees half of it.

The viewer lists the runs (ranks of a multi-node run are labelled
`rank r / n`) and shows each table; `/api/runs` and `/api/runs/<id>` return the
same as JSON, and `/healthz` answers `ok`. On the platform these sit under the
entry's sub-path (`GPUWORKS_BASE_PATH`), and every request but `/healthz` must
carry the platform's identity header (`GPUWORKS_IDENTITY_SECRET` set; without
it, off the platform, nothing is checked).

## Offered to other apps

The resident service declares what other apps may use through the platform
([calling another app](../../docs/how-to/run-apps.md#调用另一个应用)):

- the API `runs` (`/api/runs`, `GET` and `HEAD`): another app calls
  `$GPUWORKS_APPS_URL/<instance>/api/runs` and `.../api/runs/<id>` and gets the
  runs and their tables as JSON;
- the page `run` (`/run`, parameter `id`): the console opens
  `/apps/open/<instance>/run?id=<run id>` at that run's page.

## Image

`Dockerfile` builds nccl-tests v2.22.0 without MPI on the CUDA 12.8 devel
image (machine code for compute capability 7.0 through 12.0, PTX for newer),
builds the app binary, and copies both onto the CUDA 12.8 runtime image, which
carries NCCL. The image needs a driver that supports CUDA 12 (R525 or newer).

## Licence

The app is part of gpuworks (Apache-2.0). The image contains nccl-tests,
Copyright (c) 2016-2017, NVIDIA CORPORATION, under the BSD 3-Clause licence;
its licence text is installed at `/opt/nccl-tests/LICENSE.txt`.
