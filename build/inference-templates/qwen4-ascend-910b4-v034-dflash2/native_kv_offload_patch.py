#!/usr/bin/env python3
"""Idempotent patch for vLLM-Ascend 0.34.0rc1 native Host DRAM KV offloading on hybrid models (Qwen4 QSA)."""
import pathlib

TARGET = pathlib.Path(
    "/vllm-workspace/vllm-ascend/vllm_ascend/distributed/kv_transfer/"
    "kv_pool/kv_offload/native/offloading_connector.py"
)
MARKER = "QWEN4_HYBRID_NATIVE_OFFLOAD_PATCH"


def apply_patch(path: pathlib.Path = TARGET) -> bool:
    text = path.read_text(encoding="utf-8")
    if MARKER in text:
        print(f"[patch] already applied ({MARKER}): {path}")
        return False

    old1 = (
        "    bytes_per_physical_block = sum(size for _, size in selected)\n"
        "    factor = unpadded_page_size_bytes // bytes_per_physical_block\n"
        "    return tuple("
    )
    new1 = (
        "    bytes_per_physical_block = sum(size for _, size in selected)\n"
        "    factor = unpadded_page_size_bytes // bytes_per_physical_block\n"
        "    # QWEN4_HYBRID_NATIVE_OFFLOAD_PATCH: coalesce contiguous interleaved K/V\n"
        "    # views sharing one storage with stride_bytes == sum(part_bytes) into a\n"
        "    # single [num_blocks, unpadded_page_size_bytes] int8 view (factor > 1).\n"
        "    if len(selected) > 1:\n"
        "        ordered = sorted(selected, key=lambda item: item[0].data_ptr())\n"
        "        first_part = ordered[0][0]\n"
        "        storage_ptr = first_part.untyped_storage().data_ptr()\n"
        "        stride_bytes = first_part.stride(0) * first_part.element_size()\n"
        "        cursor = first_part.data_ptr()\n"
        "        contiguous_tile = (\n"
        "            stride_bytes == bytes_per_physical_block\n"
        "            and all(\n"
        "                part.untyped_storage().data_ptr() == storage_ptr\n"
        "                and part.shape[0] >= num_blocks * factor\n"
        "                and part.stride(0) * part.element_size() == stride_bytes\n"
        "                for part, _ in ordered\n"
        "            )\n"
        "        )\n"
        "        if contiguous_tile:\n"
        "            for part, part_bytes in ordered:\n"
        "                if part.data_ptr() != cursor:\n"
        "                    contiguous_tile = False\n"
        "                    break\n"
        "                exp_stride = 1\n"
        "                for sz, st in zip(reversed(part.shape[1:]), reversed(part.stride()[1:])):\n"
        "                    if sz > 1 and st != exp_stride:\n"
        "                        contiguous_tile = False\n"
        "                        break\n"
        "                    exp_stride *= sz\n"
        "                if not contiguous_tile:\n"
        "                    break\n"
        "                cursor += part_bytes\n"
        "        if contiguous_tile and cursor == first_part.data_ptr() + bytes_per_physical_block:\n"
        "            byte_offset = first_part.storage_offset() * first_part.element_size()\n"
        "            raw = torch.empty(0, dtype=torch.int8, device=first_part.device).set_(first_part.untyped_storage())\n"
        "            view = torch.as_strided(\n"
        "                raw,\n"
        "                (num_blocks, unpadded_page_size_bytes),\n"
        "                (bytes_per_physical_block * factor, 1),\n"
        "                byte_offset,\n"
        "            )\n"
        "            return ((view, unpadded_page_size_bytes),)\n"
        "    return tuple("
    )

    old2 = (
        "                if isinstance(layer_spec, AttentionSpec):\n"
        "                    if isinstance(layer_cache, torch.Tensor):\n"
        "                        page_size_bytes = layer_spec.page_size_bytes\n"
        "                        element_size = layer_cache.element_size()\n"
        "                        block_stride_bytes = (\n"
        "                            layer_cache.stride(0) * element_size\n"
        "                            if layer_is_packed.get(layer_name, False)\n"
        "                            else page_size_bytes\n"
        "                        )\n"
        "                        raw = torch.empty(0, dtype=torch.int8, device=layer_cache.device).set_(\n"
        "                            layer_cache.untyped_storage()\n"
        "                        )\n"
        "                        view = torch.as_strided(\n"
        "                            raw,\n"
        "                            (num_blocks, page_size_bytes),\n"
        "                            (block_stride_bytes, 1),\n"
        "                            layer_cache.storage_offset() * element_size,\n"
        "                        )\n"
        "                        add_view(\n"
        "                            layer_name,\n"
        "                            view,\n"
        "                            layer_spec.unpadded_page_size_bytes,\n"
        "                            mappings.get(layer_name),\n"
        "                        )"
    )
    new2 = (
        "                if isinstance(layer_spec, AttentionSpec):\n"
        "                    if isinstance(layer_cache, torch.Tensor):\n"
        "                        unpadded_page_size_bytes = layer_spec.unpadded_page_size_bytes\n"
        "                        element_size = layer_cache.element_size()\n"
        "                        bytes_per_physical_block = math.prod(layer_cache.shape[1:]) * element_size\n"
        "                        if (\n"
        "                            bytes_per_physical_block > 0\n"
        "                            and unpadded_page_size_bytes % bytes_per_physical_block == 0\n"
        "                            and unpadded_page_size_bytes > bytes_per_physical_block\n"
        "                        ):\n"
        "                            factor = unpadded_page_size_bytes // bytes_per_physical_block\n"
        "                            view = _make_int8_block_view(\n"
        "                                layer_cache,\n"
        "                                num_blocks,\n"
        "                                factor,\n"
        "                                bytes_per_physical_block,\n"
        "                            )\n"
        "                            add_view(\n"
        "                                layer_name,\n"
        "                                view,\n"
        "                                unpadded_page_size_bytes,\n"
        "                                mappings.get(layer_name),\n"
        "                            )\n"
        "                        else:\n"
        "                            page_size_bytes = layer_spec.page_size_bytes\n"
        "                            block_stride_bytes = (\n"
        "                                layer_cache.stride(0) * element_size\n"
        "                                if layer_is_packed.get(layer_name, False)\n"
        "                                else page_size_bytes\n"
        "                            )\n"
        "                            raw = torch.empty(0, dtype=torch.int8, device=layer_cache.device).set_(\n"
        "                                layer_cache.untyped_storage()\n"
        "                            )\n"
        "                            view = torch.as_strided(\n"
        "                                raw,\n"
        "                                (num_blocks, page_size_bytes),\n"
        "                                (block_stride_bytes, 1),\n"
        "                                layer_cache.storage_offset() * element_size,\n"
        "                            )\n"
        "                            add_view(\n"
        "                                layer_name,\n"
        "                                view,\n"
        "                                unpadded_page_size_bytes,\n"
        "                                mappings.get(layer_name),\n"
        "                            )"
    )

    old3 = (
        "    def __init__(\n"
        "        self,\n"
        "        vllm_config: VllmConfig,\n"
        "        role: KVConnectorRole,\n"
        "        kv_cache_config: KVCacheConfig,\n"
        "    ) -> None:\n"
        "        super().__init__(vllm_config, role, kv_cache_config)"
    )
    new3 = (
        "    def __init__(\n"
        "        self,\n"
        "        vllm_config: VllmConfig,\n"
        "        role: KVConnectorRole,\n"
        "        kv_cache_config: KVCacheConfig,\n"
        "    ) -> None:\n"
        "        sizing_config = kv_cache_config\n"
        "        tensors = kv_cache_config.kv_cache_tensors\n"
        "        if (\n"
        "            kv_cache_config.hisparse_host_num_blocks is None\n"
        "            and kv_cache_config.num_blocks > 0\n"
        "            and len(tensors) > 1\n"
        "            and all(t.offset == 0 and t.layer_stride == 0 for t in tensors)\n"
        "        ):\n"
        "            total_size = sum(t.size for t in tensors)\n"
        "            sizing_config = replace(\n"
        "                kv_cache_config,\n"
        "                kv_cache_tensors=[replace(tensors[0], size=total_size), *tensors[1:]],\n"
        "            )\n"
        "        super().__init__(vllm_config, role, sizing_config)\n"
        "        self._kv_cache_config = kv_cache_config\n"
        "        if self.connector_scheduler is not None:\n"
        "            self.connector_scheduler.kv_cache_config = kv_cache_config"
    )

    for idx, (old, new) in enumerate(((old1, new1), (old2, new2), (old3, new3)), 1):
        assert old in text, f"[patch] hunk {idx} anchor not found in {path}"
        assert text.count(old) == 1, f"[patch] hunk {idx} matched {text.count(old)}x in {path}"
        text = text.replace(old, new, 1)

    text += "\n_gw_hybrid_native_kv_offload_patched = True\n"
    path.write_text(text, encoding="utf-8")
    print(f"[patch] applied {MARKER} to {path}")
    return True


if __name__ == "__main__":
    apply_patch()
