# Ascend vLLM Native HCCL RoCE PD (`vllm-ascend-hccl`)

Runner-image layer installed into CANN vLLM images when `ASCEND_VLLM_PD_HCCL=1`
(guarded by `REQUIRES="... vllm_ascend_pd"`).

## Problem Solved

On Ascend 910B4 clusters, Mooncake's `AscendDirectTransport` (ADXL) behind
`MooncakeConnectorV1` stalls for **4.38–4.73 s per KV pull** under concurrent
prefill or active decode, collapsing `c=4` 4K prefill throughput to ~1.58K
tok/s and stalling background 8K prefills to >12 s.

## Design

- **Native CANN `libhccl.so` RoCE engine (`hccl_kv_te.cpp` + `hccl_roce_transfer_engine.py`)**:
  - Hooks `vllm_ascend.distributed.kv_transfer.utils.mooncake_transfer_engine.GlobalTE.get_transfer_engine`
    only when `VLLM_ASCEND_PD_HCCL=1` (completely inert when unset, preserving
    upstream `vllm-ascend-mooncake` / ADXL behavior).
  - Guards the type-only `from mooncake.engine import TransferEngine` import in
    `mooncake_connector.py` so `vllm-ascend-hccl` runs without requiring
    `mooncake-transfer-engine-npu`.
  - Dynamically initializes 2-rank HCCL RoCE communicators per `(Prefill, Decode)`
    worker pair over TCP handshake (`HcclGetRootInfo` / `HcclCommInitRootInfo`).
  - **Double-buffered 2-stream pipelining (`2 × 32 MiB` HBM staging)**:
    overlaps `aclrtMemcpyAsync` pack/unpack on `copy_stream` with `HcclSend`/`HcclRecv`
    on `hccl_stream` via `aclrtEvent` handoffs, with one request-level TCP
    descriptor and one end-of-request ACK (zero per-slab RTT or sync bubbles).
  - **Address sorting + contiguous-run coalescing**: sorts interleaved
    per-block/per-layer slices by remote source address and merges adjacent
    `(src, dst)` runs in Python plus independent sender/receiver coalescing in
    C++, cutting `12,024` 16K slices down to `576` merged descriptors (~21×).

## Environment Variables

| Variable | Default | Meaning |
|---|---|---|
| `VLLM_ASCEND_PD_HCCL` | unset | Set to `1` to enable `HcclReadTransferEngine` (set automatically by pdmode `vllm-ascend-hccl`). |
| `VLLM_ASCEND_PD_HCCL_STAGE_MB` | `64` | Total HBM staging budget in MiB (split into two equal double-buffer slots, default `2 × 32 MiB`). |
| `VLLM_ASCEND_PD_HCCL_LIB` | `/opt/gpuworks/vllm-ascend-pd/libhccl_kv_te.so` | Override path to compiled native shared library. |

## Verified 910B4 Cross-Node 1P1D Benchmarks (`Qwen3-8B` BF16, 32K)

Measured across two Ascend 910B4 hosts (`vllm-ascend 0.34.0rc1`, direct async PD proxy):

| Workload | ADXL (`vllm-ascend-mooncake`) | Native HCCL RoCE (`vllm-ascend-hccl`) | Gain |
|---|---:|---:|---:|
| Cold 2K / 4K / 8K / 16K | `269.8 / 478.5 / 1002.8 / 2527.1 ms` | `271.6 / 485.2 / 1011.6 / 2544.1 ms` | Parity (`<1.4%`) |
| Concurrent `c=4 @ 4K` | `1,579 tok/s` (`10.29 s`) | **`7,852 tok/s`** (`2.07 s`) | **4.97×** |
| Concurrent `c=4 @ 8K` | `3,995 tok/s` (`8.35 s`) | **`8,081 tok/s`** (`4.13 s`) | **2.02×** |
| Decode `c=8` | `235.9 tok/s` (`TTFT 3,817 ms`) | **`321.5 tok/s`** (`TTFT 272 ms`) | **1.36×** |
| Decode + 4× 8K BG | BG `12,396 ms` (KV pull `4,377 ms`) | **BG `2,250 ms`** (KV pull `88–92 ms`) | **5.51×** |
