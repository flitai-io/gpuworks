# Ascend SGLang PD (HCCL RoCE) & Prefill Triton JIT Fixes

Opt-in build layer for CANN SGLang runner images (enabled when `REQUIRES` includes `ascend_pd` in `build/runner-images/cann/Dockerfile.sglang`, leaving existing immutable revisions untouched).

## Components

1. **Dynamic nP × mD Native CANN `libhccl.so` RoCE Transfer Engine (`hccl_kv_te.cpp`, `ascend_hccl_transfer_engine.py`)**
   - Opt-in via `SGLANG_ASCEND_PD_HCCL=1` (paired with GPUWorks PD mode `sglang-ascend-hccl`). Inert when unset so upstream `memfabric_hybrid` behavior is preserved on drivers that support it.
   - Works around two 910B4 C10-driver blockers in `memfabric_hybrid 1.0.8`: `RaSendWr` returning `528102` (`RA_ERR_NOT_SUPPORT` on `DEVICE_RDMA`), and logical-vs-physical device-index mismatch on single non-zero card containers.
   - Each Decode rank binds an ephemeral TCP control listener and advertises `<host>:<port>` as its SGLang `session_id`; Prefill ranks lazily establish a 2-rank `HcclComm` per Decode peer on first transfer and coalesce scattered HBM/host blocks into a shared 64 MiB HBM slab (`SGLANG_ASCEND_PD_STAGE_MB`). Measured at 14.9–17.5 GB/s across two 910B4 nodes.

2. **Ascend Prefill Triton Runtime JIT-Stall Elimination (`install_ascend_pd.py`)**
   - `srt/hardware_backend/npu/allocator_npu.py`: routes `alloc_extend` to `alloc_extend_naive` by default (opt back in via `SGLANG_ASCEND_TRITON_ALLOC_EXTEND=1`), avoiding `~2.3s` `bishengir` recompiles for every unseen `(next_power_of_2(bs), next_power_of_2(extend_num_tokens))` bucket.
   - `sgl_kernel_npu/norm/split_qkv_rmsnorm_rope.py`: adds `do_not_specialize=["batch_size"]`, avoiding `~4.7s` recompiles when `num_tokens % 16 == 0` vs `!= 0`.
   - `kernels/ops/memory/common.py` (`write_req_to_token_pool_triton`) & `kernels/ops/attention/position.py` (`compute_position_kernel`): adds `do_not_specialize` on dynamic pointer arguments to prevent alignment-flip recompiles.
