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
ixsmi 5.0.0 on 2026-12-10. The topology capture omits trailing spaces.

- `ixsmi-mr-v100-apps.txt` is `ixsmi
  --query-compute-apps=pid,process_name,gpu_bus_id,used_gpu_memory
  --format=csv,noheader,nounits` captured on 2026-12-10. The second row is
  the command line ixsmi prints verbatim, including its comma and quotes.
- `iluvatar-topo-m.txt` is `ixsmi topo -m` from the same 2026-12-10 session:
  four MR-V100 cards on NUMA 3, all PXB links, CPU affinity 24-31,88-95.
