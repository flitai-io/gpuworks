"""Runtime fixes for vLLM-Ascend native Host DRAM KV offloading on hybrid models.

Fixes three upstream vllm-ascend v0.34.0rc1 bugs in
`vllm_ascend.distributed.kv_transfer.kv_pool.kv_offload.native.offloading_connector`:

1. `_canonicalize_split_cache`: hybrid models whose attention manager block
   spans multiple physical kernel blocks (factor > 1, e.g. Qwen4 QSA_MAIN with
   block_size=640 / kernel_block_size=128 = factor 5) expose interleaved K/V
   views under BLNHC where `stride(0) * element_size == sum(part_bytes)`.
   Coalesce contiguous interleaved parts sharing one storage into a single
   zero-copy `[num_blocks, unpadded_page_size_bytes]` int8 view.
2. `AscendOffloadingConnectorWorker.register_kv_caches`: single-tensor
   `AttentionSpec` layers with `factor > 1` (e.g. Qwen4 QSA_COMPRESSED
   `*.indexer.compressed_key_cache`, where `unpadded_page_size_bytes` is a
   multiple > 1 of `bytes_per_physical_block`) previously strided by a single
   physical block (`layer_cache.stride(0) * element_size`), corrupting blocks
   b > 0 on L2 reload. Wrap such single tensors as 1-tuples so they go through
   `_canonicalize_split_cache` -> `_make_int8_block_view(..., factor, ...)`.
3. `AscendOffloadingConnector.__init__`: aggregate multi-tensor
   `kv_cache_tensors` total size for CPU pool sizing when each tensor has
   `offset == 0 and layer_stride == 0`, while preserving the original
   `kv_cache_config` on the connector and scheduler.
"""
from __future__ import annotations

from dataclasses import replace
import math


def _is_contiguous_tail(tensor) -> bool:
    expected = 1
    for size, stride in zip(reversed(tensor.shape[1:]), reversed(tensor.stride()[1:])):
        if size > 1 and stride != expected:
            return False
        expected *= size
    return True


def _try_coalesce_interleaved_parts(torch_mod, parts, num_blocks: int, unpadded_page_size_bytes: int):
    if num_blocks <= 0 or unpadded_page_size_bytes <= 0:
        return None
    if len(parts) <= 1 or any(not isinstance(part, torch_mod.Tensor) for part in parts):
        return None
    if any(len(part.shape) < 1 for part in parts):
        return None
    part_block_bytes = tuple(math.prod(part.shape[1:]) * part.element_size() for part in parts)
    if any(size <= 0 for size in part_block_bytes):
        return None

    # Preserve upstream full-view detection when one part already covers all parts.
    for part, part_bytes in sorted(zip(parts, part_block_bytes), key=lambda item: item[1], reverse=True):
        if unpadded_page_size_bytes % part_bytes:
            continue
        factor = unpadded_page_size_bytes // part_bytes
        if factor <= 0:
            continue
        start = part.data_ptr()
        end = start + part_bytes
        storage_ptr = part.untyped_storage().data_ptr()
        if (
            all(
                other.untyped_storage().data_ptr() == storage_ptr
                and start <= other.data_ptr()
                and other.data_ptr() + other_bytes <= end
                for other, other_bytes in zip(parts, part_block_bytes)
            )
            and part.shape[0] >= num_blocks * factor
        ):
            return None

    bytes_per_physical_block = sum(part_block_bytes)
    if bytes_per_physical_block <= 0 or unpadded_page_size_bytes % bytes_per_physical_block:
        return None
    factor = unpadded_page_size_bytes // bytes_per_physical_block
    if factor <= 0:
        return None

    ordered = sorted(zip(parts, part_block_bytes), key=lambda item: item[0].data_ptr())
    first_part = ordered[0][0]
    storage_ptr = first_part.untyped_storage().data_ptr()
    stride_bytes = first_part.stride(0) * first_part.element_size()
    if stride_bytes != bytes_per_physical_block:
        return None

    cursor = first_part.data_ptr()
    for part, part_bytes in ordered:
        if (
            part.untyped_storage().data_ptr() != storage_ptr
            or part.shape[0] < num_blocks * factor
            or part.stride(0) * part.element_size() != stride_bytes
            or part.data_ptr() != cursor
            or not _is_contiguous_tail(part)
        ):
            return None
        cursor += part_bytes

    if cursor != first_part.data_ptr() + bytes_per_physical_block:
        return None

    byte_offset = first_part.storage_offset() * first_part.element_size()
    raw = torch_mod.empty(0, dtype=torch_mod.int8, device=first_part.device).set_(
        first_part.untyped_storage()
    )
    view = torch_mod.as_strided(
        raw,
        (num_blocks, unpadded_page_size_bytes),
        (bytes_per_physical_block * factor, 1),
        byte_offset,
    )
    return ((view, unpadded_page_size_bytes),)


def patch_native_kv_offload(mod, *, is_rank0_fn=None) -> bool:
    """Install hybrid native KV-offload fixes onto an imported offloading_connector module."""
    if getattr(mod, "_gw_hybrid_native_kv_offload_patched", False):
        return False

    orig_canon = getattr(mod, "_canonicalize_split_cache", None)
    worker_cls = getattr(mod, "AscendOffloadingConnectorWorker", None)
    conn_cls = getattr(mod, "AscendOffloadingConnector", None)
    if orig_canon is None or worker_cls is None or conn_cls is None:
        return False

    torch_mod = getattr(mod, "torch", None)
    if torch_mod is None:
        import torch as torch_mod

    attention_spec_cls = getattr(mod, "AttentionSpec", None)
    uniform_specs_cls = getattr(mod, "UniformTypeKVCacheSpecs", None)

    def _canonicalize_split_cache_opt(cache_parts, num_blocks: int, unpadded_page_size_bytes: int):
        parts = tuple(cache_parts)
        coalesced = _try_coalesce_interleaved_parts(
            torch_mod, parts, num_blocks, unpadded_page_size_bytes
        )
        if coalesced is not None:
            return coalesced
        return orig_canon(parts, num_blocks, unpadded_page_size_bytes)

    orig_register = worker_cls.register_kv_caches

    def _register_kv_caches_opt(self, kv_caches):
        normalized = kv_caches
        kv_cache_config = getattr(self, "kv_cache_config", None)
        if kv_cache_config is None:
            kv_cache_config = getattr(self, "_kv_cache_config", None)
        if (
            attention_spec_cls is not None
            and kv_cache_config is not None
            and isinstance(kv_caches, dict)
        ):
            copied = None
            for group in getattr(kv_cache_config, "kv_cache_groups", ()):
                group_spec = group.kv_cache_spec
                per_layer_specs = (
                    group_spec.kv_cache_specs
                    if uniform_specs_cls is not None and isinstance(group_spec, uniform_specs_cls)
                    else {}
                )
                for layer_name in group.layer_names:
                    layer_cache = kv_caches.get(layer_name)
                    if not isinstance(layer_cache, torch_mod.Tensor) or len(layer_cache.shape) < 1:
                        continue
                    layer_spec = per_layer_specs.get(layer_name, group_spec)
                    if not isinstance(layer_spec, attention_spec_cls):
                        continue
                    unpadded_page_size_bytes = getattr(layer_spec, "unpadded_page_size_bytes", None) or 0
                    bytes_per_physical_block = (
                        math.prod(layer_cache.shape[1:]) * layer_cache.element_size()
                    )
                    if (
                        bytes_per_physical_block > 0
                        and unpadded_page_size_bytes > bytes_per_physical_block
                        and unpadded_page_size_bytes % bytes_per_physical_block == 0
                    ):
                        if copied is None:
                            copied = dict(kv_caches)
                        copied[layer_name] = (layer_cache,)
            if copied is not None:
                normalized = copied
        return orig_register(self, normalized)

    orig_init = conn_cls.__init__

    def _connector_init_opt(self, vllm_config, role, kv_cache_config=None):
        sizing_config = kv_cache_config
        tensors = getattr(kv_cache_config, "kv_cache_tensors", None) or ()
        if (
            getattr(kv_cache_config, "hisparse_host_num_blocks", None) is None
            and (getattr(kv_cache_config, "num_blocks", None) or 0) > 0
            and len(tensors) > 1
            and all(t.offset == 0 and t.layer_stride == 0 for t in tensors)
        ):
            total_size = sum(t.size for t in tensors)
            sizing_config = replace(
                kv_cache_config,
                kv_cache_tensors=[replace(tensors[0], size=total_size), *tensors[1:]],
            )
        orig_init(self, vllm_config, role, sizing_config)
        self._kv_cache_config = kv_cache_config
        if hasattr(self, "kv_cache_config"):
            self.kv_cache_config = kv_cache_config
        for attr_name in ("connector_scheduler", "connector_worker"):
            sub = getattr(self, attr_name, None)
            if sub is not None:
                if hasattr(sub, "kv_cache_config") or not hasattr(sub, "_kv_cache_config"):
                    sub.kv_cache_config = kv_cache_config
                if hasattr(sub, "_kv_cache_config"):
                    sub._kv_cache_config = kv_cache_config

    mod._canonicalize_split_cache = _canonicalize_split_cache_opt
    worker_cls.register_kv_caches = _register_kv_caches_opt
    conn_cls.__init__ = _connector_init_opt
    mod._gw_hybrid_native_kv_offload_patched = True

    if is_rank0_fn is None or is_rank0_fn():
        print(
            "[PATCH-GEN-V5] AscendOffloadingConnector hybrid native KV-offload fix installed",
            flush=True,
        )
    return True
