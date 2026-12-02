# Acceptance tests

A gpuworks app for hardware acceptance of GPU nodes. Every test is one job of
the app; the resident service `web` runs **suites** — many tests over many
nodes as one action — through the platform API and reports them as a node by
test matrix with every GPU's checks against their thresholds.

| Job | Test | Tool | Cards |
|---|---|---|---|
| `dcgm-diag` | NVIDIA DCGM's diagnostic at a level (1–4), one diag per GPU model | [DCGM](https://github.com/NVIDIA/DCGM) 4.8.0 (fetched, see [DCGM](#dcgm-diag)) | all idle, NVIDIA |
| `burn` | Full load for a time; fails on a faulty result, a dead worker, no work or (optional) too hot | [gpu-burn](https://github.com/wilicc/gpu-burn) | all idle, NVIDIA |
| `nvbandwidth` | Copy-engine memcpy bandwidth host↔device per GPU and device↔device per GPU pair | [nvbandwidth](https://github.com/NVIDIA/nvbandwidth) v0.9 | all idle, NVIDIA |
| `nccl-single` | One NCCL collective over the GPUs of one node | [nccl-tests](https://github.com/NVIDIA/nccl-tests) v2.22.0 | all idle, NVIDIA |
| `nccl-nic` | The same, forced through the node's network adapters (the InfiniBand-fallback check) | nccl-tests | all idle, NVIDIA; privileged |
| `nccl-multi` | One NCCL collective across 2–64 nodes, one rank per node | nccl-tests | all idle on each node, NVIDIA |
| `storage-fio` | Sequential write then read of a bounded file in the instance's (or app's) data directory | [fio](https://github.com/axboe/fio) 3.41 | none |
| `cpu-mem` | CPU and memory stress with verified memory patterns | [stress-ng](https://github.com/ColinIanKing/stress-ng) V0.20.01 | none |

One image, `gpuworks/app-acceptance:0.4.0` (2.9 GB unpacked, 1.0 GB
compressed), holds every tool and one binary, `acceptance-app`, whose
subcommands are `serve` and one per job. The app follows the
[app format](../../docs/reference/app-format.md): plain `docker compose` runs
it, and the platform runs the same `compose.yaml`.

## Suites

On the platform, the app's page (the view **Suites**) starts and reports
suites. A suite is a list of steps over a set of target nodes:

- **Presets** — `quick` (DCGM level 1, a 60 s burn-in, NCCL within the node;
  about five minutes), `standard` (DCGM level 2, a 10-minute burn-in,
  nvbandwidth, nccl-single, nccl-nic, storage, CPU/memory, then nccl-multi over
  the nodes that passed burn and nccl-single) and `full` (DCGM level 3, a
  one-hour burn-in and longer runs of everything). Presets are data: the app
  ships `presets.json` and copies it into the app's data directory on first
  start, where an administrator may edit it (a file that does not parse is
  reported on the form and the shipped presets are used). Each step is
  `{test, params, scope: per_node|cluster, needs: [...], stop_node_on_fail}`.
- **Custom** — every test listed, none ticked: tick the ones to run and set
  their parameters and thresholds. The form takes the parameters' titles,
  defaults and bounds from the platform (the same dictionary as the console's
  job form) and checks the values before the suite starts.
- **Targets** — the nodes the platform lists for the instance (online ones
  ticked); each per-node step takes every idle card of its node
  (`gpus: {rule: all_idle}`), the CPU tests take none.

How a suite runs (one suite is one run group on the platform, named by the
suite's ID):

- Per-node steps run node by node in parallel across nodes and in order on a
  node (its cards are exclusive to one run at a time).
- A step that fails with `stop_node_on_fail` skips the node's later steps and
  keeps the node out of cluster steps. A step whose `needs` did not pass on a
  node is skipped there.
- Cluster steps (`nccl-multi`) start once every per-node step has ended,
  over the nodes that passed their needs, at least two; ranks take all idle
  cards with `equalize`, and when that trims a node the suite says so
  ("equalized: node-a 8→4"). With fewer than two nodes the step is skipped
  with that reason.
- A start the platform refuses because cards are busy
  (`APP_JOB_CARDS_SHORT`, `APP_JOB_CARD_BUSY`), the instance's run budget
  (`APP_PLATFORM_RUNS_LIMIT`) or the API's rate is retried after a backoff
  (15 s doubling to 2 min, or `Retry-After`) until the suite's busy wait
  (minutes, on the form) runs out; the step is then skipped on that node.
  At most 48 of a suite's runs go at once.
- **Cancel** cancels the group; steps not started end as cancelled.
- The state is kept in the instance's data directory (`suites/<id>.json`). A
  resident that restarts resumes every unfinished suite from the group's runs:
  a run the platform started but the app had not recorded is attached to its
  step (same test, node and parameters), not started again.
- The suite polls its group: one summary call every 5 s, the listing only
  when the summary moved (or once a minute), and each ended run read once in
  full for its checks.
- Runs are started on behalf of the account that started the suite (its
  identity header forwarded as `X-GPUWorks-On-Behalf-Of`) for the ten minutes
  the platform accepts it; later runs of a long suite are the app's own.

The **report** (the page `suite`, parameter `id`): the node by test matrix
(pass, warn, fail, error, skip, running, waiting, with each cell's headline or
reason), a list of failures and warnings (node, GPU by host index, check,
measured value against its threshold, code and details, with links to the
app's record of the run and, when the app is served on the console's
origin, the console's run page with its logs), a per-node page with every
check by GPU, and two exports: JSON (`suites/<id>/export.json`, the same as
the API) and a printable self-contained HTML page (`suites/<id>/report.html`:
styles inline, no script, no external request). The suite list on the app's
first page is the history.

Without the platform (`GPUWORKS_PLATFORM_URL` empty) the suite pages say that
suites need it; every test still runs on its own.

## Tests, parameters and thresholds

Parameters are environment variables of the job; compose substitutes values
set in the shell, the platform fills them from its form. A threshold of `0`
only reports the figure.

### `dcgm-diag`

| Name | Default | Meaning |
|---|---|---|
| `LEVEL` | `2` | `1` deployment checks (seconds); `2` adds memory and PCIe (about a minute); `3` adds compute, targeted stress and power (several minutes per GPU); `4` adds long memory and pulse tests (an hour or more) |
| `DCGM_REPO` | NVIDIA's CUDA repository for Ubuntu 24.04 | Where to fetch the DCGM packages (a mirror for air-gapped sites) |

The job starts its own `nv-hostengine` inside its container and runs
`dcgmi diag -r LEVEL -i <ids> -j` once per GPU model (DCGM refuses a diag over
different models). Each test on each GPU is a check (`dcgm_software`,
`dcgm_memory`, `dcgm_pcie`, `dcgm_diagnostic`, `dcgm_targeted_stress`,
`dcgm_targeted_power`, ...), failed with DCGM's error as the code
(`DCGM_ERROR_<id>`) and its message, the figures the plugins print (PCIe
bandwidth and latency, Gflop/s, power) as metrics. The run fails when any
DCGM test fails. It needs no privileged container: levels 1–3 ran
unprivileged on real GPUs.

DCGM is not in the image. Its source is Apache-2.0, but NVIDIA's binary
packages are under the NVIDIA Data Center GPU Manager License, which does not
allow redistribution. On its first run the job downloads the eleven pinned
4.8.0-2 packages it needs (about 19 MB; not DCGM's multi-gigabyte CUDA
libraries — the image's cuBLAS serves its plugins), checks each against its
SHA-256, keeps them in the app's data directory (`tools/dcgm/4.8.0-2/`) for
later runs and unpacks them into the container. DCGM picks its plugins by the
driver's CUDA version; the CUDA 12 plugins also serve newer drivers. A node
without access to NVIDIA's repository needs `DCGM_REPO` pointing at a mirror,
or the files placed in that directory.

### `burn`

| Name | Default | Meaning |
|---|---|---|
| `DURATION` | `60` | Seconds of load (10–604800); presets use 600 and 3600 |
| `MEMORY_PERCENT` | `90` | Share of each GPU's free memory gpu-burn fills |
| `PRECISION` | `single` | `single` (FP32) or `double` (FP64) |
| `MAX_TEMP_C` | `0` | A GPU whose peak temperature goes above this fails (`GPU_TOO_HOT`) |

A GPU passes when gpu-burn called it `OK`, counted no faulty result (the
limit is 0 and fixed), its worker did not die and it did work. Checks per GPU:
`burn` (errors, held to at most 0; mean Gflop/s) and `burn_temperature` (the
peak, held to `MAX_TEMP_C`).

### `nvbandwidth`

| Name | Default | Meaning |
|---|---|---|
| `MIN_H2D_GBS`, `MIN_D2H_GBS`, `MIN_D2D_GBS` | `0` | Least bandwidth host to device, device to host, device to device (GB/s) |
| `SAMPLES` | `3` | Samples per measurement |
| `BUFFER_MIB` | `512` | Copy buffer size |

Checks per GPU: `nvbw_h2d`, `nvbw_d2h` and, with two or more GPUs,
`nvbw_d2d` (the GPU's slowest peer). Without peer access between the GPUs
device to device is not applicable (`D2D_NO_PEER_ACCESS`).

### `nccl-single`, `nccl-nic`, `nccl-multi`

| Name | Default | Meaning |
|---|---|---|
| `TEST` | `all_reduce` | The collective (`<TEST>_perf`) |
| `MIN_BYTES`, `MAX_BYTES` | `8`, `128M` | Message sizes, doubling (binary `K`/`M`/`G`) |
| `ITERS` | `20` | Iterations per size |
| `CHECK` | `true` | Verify every result |
| `MIN_BUSBW_GBS` | `0` | Least average bus bandwidth (`BUSBW_LOW` below) |
| `TRANSPORT` (`nccl-nic` only) | `ib` | `ib`: InfiniBand/RoCE adapters; `socket`: TCP sockets |

One check of the node, `nccl_busbw`: the average bus bandwidth against its
least, the sizes with wrong values. The presets leave `MIN_BUSBW_GBS` at 0;
set it per hardware class in `presets.json` (or on the form) once you know
what your nodes reach.

`nccl-nic` turns off NCCL's peer-to-peer (`NCCL_P2P_DISABLE=1`, NVLink and
PCIe P2P) and shared-memory (`NCCL_SHM_DISABLE=1`) transports, which leaves
NCCL's network transport for traffic between the GPUs of one node, and picks
it with `NCCL_NET=IB` or `NCCL_NET=Socket`. It runs NCCL with
`NCCL_DEBUG=INFO` and checks that every channel went `via NET/...`
(`TRANSPORT_NOT_NET` otherwise); the transport is a param of the check. It is
not applicable (exit 0, check `na`) with one GPU (`SINGLE_GPU`) or, for `ib`,
on a node without an RDMA adapter (`NO_RDMA_DEVICE`). It is the one
**privileged** job: the platform gives RDMA devices (`/dev/infiniband`) only
to ranks of multi-node runs, so a single-node job reaches the adapters only
as a privileged container on the host network. A privileged container sees
every GPU of the host while the platform's `CUDA_VISIBLE_DEVICES` numbers the
granted cards from 0; the job notices and selects its cards by their host
indexes (`GPUWORKS_GPU_INDEXES`) instead.

`nccl-multi` runs one rank per node (`nodes: {min: 2, max: 64}`, host
network, 1 GiB `/dev/shm`); the platform sets the rank variables (`NNODES`,
`NODE_RANK`, `MASTER_ADDR`, `MASTER_PORT`) and, on RDMA networks, the
`NCCL_IB_*` settings and `/dev/infiniband`. The job turns the rank variables
into nccl-tests' `NCCL_COMM_ID` and `NCCL_TESTS_COMM_*` (it is built without
MPI). The image carries `libibverbs` and its providers for NCCL's IB
transport. Without the platform, run it by hand on each machine with the host
network, rank 0 first:

```bash
docker run --rm --gpus all --network host --shm-size=1g -v "$PWD/data:/data" \
  -e NNODES=2 -e NODE_RANK=0 -e MASTER_ADDR=10.0.0.1 -e MASTER_PORT=29500 \
  gpuworks/app-acceptance:0.4.0 acceptance-app nccl-multi
```

### `storage-fio`

| Name | Default | Meaning |
|---|---|---|
| `TARGET` | `instance` | `instance`: the instance's data directory (`/instance`); `app`: the app's (`/data`) |
| `SIZE_MIB` | `1024` | File size (16–65536) |
| `RUNTIME` | `60` | Longest phase (seconds) |
| `DIRECT` | `true` | O_DIRECT (bypass the page cache) |
| `MIN_WRITE_MBS`, `MIN_READ_MBS` | `0` | Least throughput (MB/s, 10^6 bytes) |

fio (psync, 1 MiB blocks, `end_fsync`) writes then reads one file in a
directory of the run's own (`.acceptance-fio-<run>`), removed when the run
ends, cancelled or not. A directory with less than the file size plus 10%
free fails before fio runs (`STORAGE_NO_SPACE`). Checks: `storage_write`,
`storage_read`.

### `cpu-mem`

| Name | Default | Meaning |
|---|---|---|
| `DURATION` | `60` | Seconds |
| `CPU_WORKERS` | `0` | CPU stressors (0: one per CPU) |
| `VM_WORKERS` | `2` | Memory stressors |
| `MEMORY_PERCENT` | `25` | Share of the available memory they fill in all |

stress-ng runs with `--verify`; a check per stressor (`stress_cpu`,
`stress_vm`, bogo ops/s), failed when stress-ng reports it failed (a memory
error, a crash); untrustworthy metrics warn.

## Run it without the platform

You need Docker with the NVIDIA Container Toolkit. In this directory:

```bash
docker compose build                    # build gpuworks/app-acceptance:0.4.0 from source
docker compose up -d                    # the page: http://127.0.0.1:8080/ (runs; suites need the platform)
docker compose run --rm burn            # 60 s burn-in of every GPU
DURATION=600 MAX_TEMP_C=85 docker compose run --rm burn
docker compose run --rm dcgm-diag       # DCGM level 2 (fetches DCGM on first use)
docker compose run --rm nvbandwidth
docker compose run --rm nccl-single
TRANSPORT=socket docker compose run --rm nccl-nic
docker compose run --rm storage-fio
docker compose run --rm cpu-mem
docker compose down
```

Records go to `./data` (app data) and `./instance` (instance data).

## Exit codes and records

| Exit code | Status | When |
|---|---|---|
| 0 | `passed` | The test passed (or, for `nccl-nic`, is not applicable) |
| 1 | `failed` | The tool ran and found a problem, or a threshold was missed |
| 2 | `error` | Invalid parameters (`PARAM_INVALID`), no supported GPU (`NO_ACCELERATOR`), the tool would not start or its output is unreadable, DCGM could not be fetched or started |
| 143 | `cancelled` | SIGTERM (the platform cancelling, `docker stop`, Ctrl-C) |

On the platform every job also writes the platform's
[result file](../../docs/reference/app-format.md#结果文件): verdict, headline
and checks by host GPU index, each with its metrics and its threshold as the
check's `min` or `max` param. Each run also keeps a record in the app's data
directory, `runs/<job>/<run id>/` (`output.log`, `result.json`), which the
**Runs** view lists and the page `run` shows.

## Permissions it asks for

| Permission | Why |
|---|---|
| `platform.jobs` | The resident service starts, watches and cancels its own job runs: that is what a suite is |
| `privileged` | Only `nccl-nic`, to reach the RDMA adapters of one node (see above) |
| `console_origin` | Its pages open on the console's origin under `/app/<instance>/` |
| `data`, `gpus`, `multi_node`, `host_network`, `api`, `pages` | Informational: data directories, exclusive cards, `nccl-multi` across nodes on the host network, the APIs and pages below |

## Offered to other apps

- API `runs` (`/api/runs`, `/api/runs/<id>`): the records of every run.
- API `suites` (`GET /api/suites`: every suite with its status and counts by
  outcome; `GET /api/suites/<id>`: one suite in full — definition, matrix
  with each cell's run and checks, failures, counts).
- Pages `run` (`id`: a run) and `suite` (`id`: a suite); every job names
  `run` as its `result_page`.

The pages honour the console's `lang` (zh/en), `theme` (light/dark) and `tz`
hints (times are shown in that zone), carry them on every link, and contain
no script.

## Image and licences

`Dockerfile` builds gpu-burn, nccl-tests (without MPI), nvbandwidth (Boost
and the CUDA runtime linked statically), fio and stress-ng (static) from
pinned upstream source on the CUDA 12.8 devel image, and copies them with the
app binary onto the CUDA 12.8 *base* image plus only cuBLAS, NCCL and the
RDMA user-space libraries. It needs a driver that supports CUDA 12 (R525 or
newer). Licences: see [NOTICE](NOTICE) (gpu-burn BSD-2-Clause, nccl-tests
BSD-3-Clause, nvbandwidth Apache-2.0, fio GPL-2.0 and stress-ng GPL-2.0+ as
separate programs, DCGM not included).
