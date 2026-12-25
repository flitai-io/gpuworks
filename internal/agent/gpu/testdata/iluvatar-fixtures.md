# Iluvatar ixsmi fixtures

Captured read-only on 2026-12-07 from node `ilu-mr-v100-host` (hostname `test`,
linux/amd64), which serves sixteen Iluvatar Corex MR-V100 cards of 32 GiB each,
driver 5.0.0, ixsmi 5.0.0. No cards, driver settings or ECC mode were changed
to produce the captures.

- `iluvatar-query-gpu-info.csv` is the output of
  `ixsmi --query-gpu=index,name,uuid,pci.bus_id,memory.total,gpu.current.power.limit,driver_version,ecc.errors.uncorrected.volatile,ecc.errors.uncorrected.aggregate --format=csv,noheader,nounits`.
  UUIDs and PCI addresses are the values ixsmi reported; the sixteen rows are
  the whole inventory.
- `iluvatar-query-gpu-metrics.csv` is the output of
  `ixsmi --query-gpu=index,uuid,memory.used,memory.total,utilization.gpu,temperature.gpu,gpu.power.draw --format=csv,noheader,nounits`.
  It records card 0 holding 30826 MiB at capture time.
- `iluvatar-ixsmi-L.txt` is the same host's `ixsmi -L` listing. No test reads
  it; it documents the device-list format for reference.

The original Docker deployment used the same node: sixteen
cards in total, with cards 0-3 selected for the four-rank vLLM instance. The
fixtures cover the whole inventory; the deployment used a subset.

## Four-card host

Captured on a separate Linux host with four 32 GiB MR-V100 cards and
ixsmi 5.0.0 on 2026-12-10.

- `ixsmi-mr-v100-apps.txt` is `ixsmi
  --query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory
  --format=csv,noheader,nounits` captured on 2026-12-10. The second row is
  the command line ixsmi prints verbatim, including its comma and quotes.
- `ixsmi-mr-v100-topo-m.txt` is `ixsmi topo -m` from the same 2026-12-10 session:
  four MR-V100 cards on NUMA 3, all PXB links, CPU affinity 24-31,88-95.

## Two-card MR-V100 DUO host

Captured read-only on 2026-12-25 from a linux/amd64 host with two 32 GiB
Iluvatar MR-V100 DUO cards and CoreX 5.0.0. No cards, driver settings or ECC
mode were changed for the captures.

- `ixsmi-mr-v100-duo-idle.txt` is the output of `ixsmi
  --query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory
  --format=csv,noheader,nounits` on the idle host: exit status 0, empty stderr,
  and exactly zero bytes on stdout.
- `ixsmi-mr-v100-duo-topo-m.txt` is `ixsmi topo -m` from the same host. It records
  `INTE` between the two cards, both on NUMA 1 with CPU affinity `32-63,96-127`.

Both topology fixtures retain the ANSI underlining. To pass the repository
whitespace check, only the four trailing spaces on the header line were
removed. Adding them back before the first newline reproduces the captures.
