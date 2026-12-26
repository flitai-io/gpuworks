# vLLM-Ascend (`v0.32.0rc1` & `v0.34.0rc1`) Long-Context & KV-Offload Fixes (Ascend 910B)

Opt-in build fixes for `cann9.2-910b-vllm0.32.0rc1` and `cann9.3-910b-vllm0.34.0rc1` candidate images (enabled via `ARG ASCEND_VLLM_LONGCTX_FIXES=1` in `build/runner-images/cann/Dockerfile.vllm`; default `0` leaves existing immutable `r1` recipes untouched).

## Components

1. **General Python V5 Runtime Hook (`sitecustomize_general_v4.py`):**
   - Installed via `gpuworks_vllm_ascend_general_v4.pth` in `site-packages` (cannot be shadowed by an earlier `sitecustomize.py` on `sys.path`).
   - Pre-AllGather INT8 dynamic quantization for `PrepareAndFinalizeWithAllGather` (DP, PCP, and EP-SP with rank-consistent global token count + `can_pre_quant` guard to prevent EP collective deadlocks, delegating `replace_allreduce=True` to upstream).
   - Pipelined async scale + token AllToAllV in `TokenDispatcherWithAll2AllV`.
   - Topology-aware PCP ALLGATHER / DP ALLTOALL MoE communication selector.
   - DSpark EPLB compatibility fix + deadlock-free (`dp_size == 1`) non-final prefill chunk skip.
   - `quantize_indexer_query` Triton `BLOCK_ROWS=32`.
   - Opt-in `NPUCommunicator.all_reduce` PCIe IPC P2P/12-bit BF16 Lossless Push hook (`PATCH_PCIE_P2P_AR=1`, `<= 8 MiB` default) with automatic PCIe-vs-HCCS detection and graceful HCCL fallback.
   - Hybrid native Host DRAM KV-offload fix (`hybrid_native_kv_offload.py`, hooked on `AscendOffloadingConnector`): coalesces contiguous interleaved split K/V views with `factor > 1` (e.g. Qwen4 `QSA_MAIN`), fixes single-tensor `factor > 1` manager-block striding (e.g. Qwen4 `QSA_COMPRESSED` `*.indexer.compressed_key_cache`) to prevent silent L2 reload corruption, and aggregates multi-tensor `kv_cache_tensors` pool sizing.

2. **AscendC `VllmAscendQuantLightningIndexerV2` — QLI v8 (`ascendc_qli_v8/`):**
   - Auto-selected via strict zero-fuzz `patch -p1 -F0 --force` against `csrc/attention/quant_lightning_indexer_v2/op_kernel/arch22/` (preserving upstream CANN-2.0 license headers intact):
     - **`ascendc_qli_v8_v032.patch` (`v0.32.0rc1` / CANN 9.2):** 4-slot L0C (`32 KB/slot`), double-buffered `cQK[0/1]`, monotonic dual-slot `cWS` (`wsCSlotIdx_ & 1`) + overlapped `l0bS[0/1]` across sub-rows eliminating mid-block FIX stalls for `G=32` (+34.2% vs QLI v7, +21.8% vs stock), 2-slot Key L1 (`32 KB`), fast `kCacheBlockSize == 128` shift-only PA DMA, and `mode=2` two-level bitmap skip (`4.7x` at 128K, `15.4x` at 512K) strictly within `HOST_USER_WS_PER_CORE_ARCH22` (`4,326,400 B/AIC`) and `s2BaseSize == 2048`.
     - **`ascendc_qli_v8_v034.patch` (`v0.34.0rc1` / CANN 9.3):** Fixes upstream's rolling `prefetchNextK` guard (which was disabled whenever `kCacheBlockSize == 128`), adds fast shift-only `kCacheBlockSize == 128` PA DMA, and ports the DMA-backed `mode=2` two-level bitmap skip for `!hasCandidateBlockLength_` (`6.9x` faster at 512K, `2.0x` at 128K) while preserving upstream's `candDriven` and LD split-core paths.

3. **AscendC `FusedQuantLightningIndexerManage` — FQLIM v1 Stage 3b (`ascendc_fqlim_v1/ascendc_fqlim_v1.patch`):**
   - Minimal unified diff applied strictly via `patch -p1 -F0 --force` against `csrc/attention/fused_quant_lightning_indexer_manage/op_kernel/` on BOTH `v0.32.0rc1` and `v0.34.0rc1` (preserving upstream CANN-2.0 license headers intact).
   - Union Vector Core register-only binary-tree merge (`MergeManySortedUb`, including single-list dedup/`-1` filtering), `__ubuf__` pointer access, empty-chunk skip (`ReduceMin<float>`), and bulk DMA eviction/insertion.
   - Cube Core `64x256` K-reuse tiling, L0A `Q+W` pinning, `LoadData2D` transpose, and guards for `blkCnt == 0` / `gSize > 64`.

4. **AscendC `HcPost` v1 (`ascendc_hc_post_v1/ascendc_hc_post_v1.patch`):**
   - Minimal unified diff applied strictly via `patch -p1 -F0 --force` against `csrc/moe/hc_post/op_kernel/hc_post_d_split.h` when present in the workspace (preserving upstream CANN-2.0 license headers intact).
   - Specializes `HcPostKernelDSplit<T1, T2, 4>` (`HC=4`, DeepSeek-V4.1-Flash & GLM-5-Next): fixes `TQue` depth `1 -> 2` (matching `InitBuffer(..., 2, ...)`), replaces `DoMal` + `sumTempBuf_` + 4x `Add` + `Brcb` with scalar `Muls` + hardware FMA `Axpy`, batches `post`/`comb` loads in 64-token chunks, and pipelines `x`+`residual` MTE2 prefetch / Vector compute / `y` MTE3 store across token and D-tile boundaries.
   - Measured on Ascend 910B4 (`HC=4, D=5120`, BF16/FP32): pure-device ACL Graph `1.14x-1.24x` faster across `B=1..512` (`6.03 -> 5.26 us` at `B=6`, `48.45 -> 39.11 us` at `B=512`), `1.16x` at cold-HBM `B=1024` (`128.0 -> 110.8 us`), and `1.07x` at cold-HBM `B=4096` (`650.7 -> 608.1 us`, `97%` of 910B4's `641 GB/s` cold HBM roofline). Verified 44/44 extreme shapes (`B=1..16384`, `D=16..7168`, all dtypes), 800 back-to-back unsynced launches, 4-stream concurrency, and 50-step mutated ACL Graph replay 100% bit-exact.

5. **AscendC `RmsNormDynamicQuant` v1 (`ascendc_rms_norm_dq_v1/ascendc_rms_norm_dq_v1.patch`):**
   - Minimal unified diff applied strictly via `patch -p1 -F0 --force` against `csrc/attention/rms_norm_dynamic_quant/op_kernel/rms_norm_dynamic_quant_normal_kernel.h` when present in the workspace (preserving upstream CANN-2.0 license headers intact).
   - Fast path for single-output, `beta`-free RMSNorm + INT8 dynamic quantization (used across DeepSeek-V3/R1/V3.2 `D=7168`, DeepSeek-V4.1-Flash `D=5120`, GLM-5 `D=5120`, and Qwen4 `D=2048/4096`): splits `inRowsQue`/`outRowsQue` into depth-2 queues within the exact upstream UB budget plus a depth-2 `scalesQue2` with an explicit `HardEvent::S_MTE3` fence, pre-casts and pre-fuses FP32 `gamma * smooth1` once per core, batches `ReduceSum` and `ReduceMax` across `rowStep` rows (guarded for `D < 64` where `repsFp32 == 0`), hoists `SetDeqScale(1.0)`, eliminates the redundant `Muls(..., 1.0)` copy, and runs a 3-stage MTE2/V/MTE3 software pipeline while preserving the original fallback path for dual-output and `beta` calls.
   - Measured on Ascend 910B4 (BF16 + `smooth_scale`): pure-device ACL Graph `1.10x-1.31x` faster at decode `B=1..128` (`14.27 -> 11.17 us` at `D=5120, B=128`), `1.51x-1.93x` faster at prefill `B=512..4096` (`206.4 -> 113.2 us` at `D=5120, B=4096`; `310.0 -> 160.4 us` at `D=7168, B=4096`), and cold-HBM `1.91x` at `D=5120, B=4096` (`218.2 -> 114.4 us`) / `1.93x` at `D=7168, B=4096` (`313.1 -> 161.9 us`). Verified 66/66 extreme shapes (`B=1..16384`, `D=16..8192`), 800 back-to-back unsynced launches, 4-stream concurrency, and 50-step mutated ACL Graph replay 100% bit-exact.

6. **Correctness Verification (`tests/test_ascendc_kernels_correctness.py`):**
   - Self-contained Ascend 910B kernel correctness regression suite: independent PyTorch FP32 reference checks for QLI v8 (`G=64` & `G=32`), `HcPost` (`HC=4` & `HC=2`, BF16/FP16/FP32, aligned & non-aligned `D`, plus ACL Graph replay parity), and `RmsNormDynamicQuant` (`D=16..7168`, BF16/FP16, with/without `smooth_scale` & `beta`, signed `gamma`) + official upstream `pytest test_fused_quant_lightning_indexer_manage.py`.
