#!/usr/bin/env python3
"""Offline unit tests for hybrid native Host DRAM KV-offload fixes.

Runs without PyTorch, NPU hardware, or CANN toolchain via `make test-runner-image-scripts`.
"""
from __future__ import annotations

from dataclasses import dataclass, field
import importlib.util
from pathlib import Path
import types
import unittest

RUNNER_DIR = Path(__file__).resolve().parent
FIX_DIR = RUNNER_DIR / "cann" / "vllm-ascend-fixes"


def _load_module(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, str(path))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class _FakeStorage:
    def __init__(self, base_ptr: int):
        self._ptr = base_ptr

    def data_ptr(self) -> int:
        return self._ptr


class _FakeTensor:
    def __init__(
        self,
        shape: tuple[int, ...],
        strides: tuple[int, ...],
        *,
        element_size: int = 2,
        storage: _FakeStorage | None = None,
        storage_offset: int = 0,
        device: str = "npu:0",
    ):
        self.shape = shape
        self._strides = strides
        self._element_size = element_size
        self._storage = storage or _FakeStorage(0x100000)
        self._storage_offset = storage_offset
        self.device = device

    def stride(self, dim: int | None = None):
        return self._strides if dim is None else self._strides[dim]

    def element_size(self) -> int:
        return self._element_size

    def untyped_storage(self) -> _FakeStorage:
        return self._storage

    def storage_offset(self) -> int:
        return self._storage_offset

    def data_ptr(self) -> int:
        return self._storage.data_ptr() + self._storage_offset * self._element_size


def _make_fake_torch():
    fake_torch = types.ModuleType("torch")
    fake_torch.Tensor = _FakeTensor
    fake_torch.int8 = "int8"

    class _RawHolder:
        def __init__(self, device):
            self.device = device
            self.storage = None

        def set_(self, storage):
            self.storage = storage
            return self

    fake_torch.empty = lambda shape, dtype=None, device=None: _RawHolder(device)
    fake_torch.as_strided = lambda raw, size, stride, offset: {
        "storage_ptr": raw.storage.data_ptr(),
        "size": size,
        "stride": stride,
        "offset": offset,
    }
    return fake_torch


@dataclass
class _FakeAttentionSpec:
    unpadded_page_size_bytes: int
    page_size_bytes: int


@dataclass
class _FakeUniformSpecs:
    kv_cache_specs: dict


@dataclass
class _FakeGroup:
    layer_names: list[str]
    kv_cache_spec: object


@dataclass
class _FakeTensorCfg:
    size: int
    offset: int = 0
    layer_stride: int = 0


@dataclass
class _FakeKVCacheConfig:
    num_blocks: int
    kv_cache_tensors: list[_FakeTensorCfg]
    kv_cache_groups: list[_FakeGroup] = field(default_factory=list)
    hisparse_host_num_blocks: int | None = None


class TestHybridNativeKVOffload(unittest.TestCase):
    def setUp(self):
        self.helper = _load_module(FIX_DIR / "hybrid_native_kv_offload.py", "gw_hybrid_kv_offload_test")

    def _make_fake_connector_module(self):
        fake_torch = _make_fake_torch()
        orig_canon_calls = []
        orig_register_calls = []
        orig_init_calls = []

        def _orig_canon(parts, num_blocks, unpadded_page_size_bytes):
            orig_canon_calls.append((parts, num_blocks, unpadded_page_size_bytes))
            return (("ORIG_CANON", unpadded_page_size_bytes),)

        class _Worker:
            def __init__(self, kv_cache_config, *, use_private_attr: bool = False):
                if use_private_attr:
                    self._kv_cache_config = kv_cache_config
                else:
                    # Matches upstream OffloadingConnectorWorker / AscendOffloadingConnectorWorker.
                    self.kv_cache_config = kv_cache_config

            def register_kv_caches(self, kv_caches):
                orig_register_calls.append(kv_caches)
                return kv_caches

        class _Connector:
            def __init__(self, vllm_config, role, kv_cache_config):
                orig_init_calls.append(kv_cache_config)
                self._kv_cache_config = kv_cache_config
                self.connector_scheduler = types.SimpleNamespace(kv_cache_config=kv_cache_config)
                self.connector_worker = _Worker(kv_cache_config)

        mod = types.SimpleNamespace(
            torch=fake_torch,
            AttentionSpec=_FakeAttentionSpec,
            UniformTypeKVCacheSpecs=_FakeUniformSpecs,
            _canonicalize_split_cache=_orig_canon,
            AscendOffloadingConnectorWorker=_Worker,
            AscendOffloadingConnector=_Connector,
        )
        return mod, orig_canon_calls, orig_register_calls, orig_init_calls

    def test_coalesces_interleaved_qsa_main_kv_views(self):
        mod, orig_canon_calls, _, _ = self._make_fake_connector_module()
        self.assertTrue(self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False))
        # Idempotent second call
        self.assertFalse(self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False))

        # Qwen4 QSA_MAIN: 10 manager blocks, factor=5 (50 physical blocks),
        # K and V each 128*1*512 BF16 (131072 B) interleaved with stride=262144 B.
        storage = _FakeStorage(0x200000)
        part_elems = 128 * 1 * 512  # 65536 elems = 131072 B
        k_view = _FakeTensor(
            (50, 128, 1, 512),
            (2 * part_elems, 512, 512, 1),
            element_size=2,
            storage=storage,
            storage_offset=0,
        )
        v_view = _FakeTensor(
            (50, 128, 1, 512),
            (2 * part_elems, 512, 512, 1),
            element_size=2,
            storage=storage,
            storage_offset=part_elems,
        )
        unpadded_page = 5 * 2 * part_elems * 2  # 1,310,720 B
        views = mod._canonicalize_split_cache((v_view, k_view), 10, unpadded_page)
        self.assertEqual(orig_canon_calls, [])
        self.assertEqual(len(views), 1)
        view, copy_bytes = views[0]
        self.assertEqual(copy_bytes, unpadded_page)
        self.assertEqual(view["storage_ptr"], 0x200000)
        self.assertEqual(view["size"], (10, unpadded_page))
        self.assertEqual(view["stride"], (unpadded_page, 1))
        self.assertEqual(view["offset"], 0)

    def test_non_contiguous_or_separate_storage_delegates_to_upstream(self):
        mod, orig_canon_calls, _, _ = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        part_elems = 128 * 1 * 512
        k_sep = _FakeTensor((50, 128, 1, 512), (part_elems, 512, 512, 1), storage=_FakeStorage(0x1000))
        v_sep = _FakeTensor((50, 128, 1, 512), (part_elems, 512, 512, 1), storage=_FakeStorage(0x9000))
        res = mod._canonicalize_split_cache((k_sep, v_sep), 10, 5 * 2 * part_elems * 2)
        self.assertEqual(res[0][0], "ORIG_CANON")
        self.assertEqual(len(orig_canon_calls), 1)

    def test_register_kv_caches_wraps_factor_gt_1_single_tensor_only(self):
        mod, _, orig_register_calls, _ = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        # Qwen4 QSA_COMPRESSED: single tensor (50, 32, 1, 128) BF16 -> 8192 B/phys block,
        # unpadded_page_size_bytes = 40960 B (factor=5).
        qsa_comp_tensor = _FakeTensor((50, 32, 1, 128), (4096, 128, 128, 1), element_size=2)
        # Regular factor=1 single tensor: 8192 B/phys block, unpadded=8192 B.
        factor1_tensor = _FakeTensor((10, 32, 1, 128), (4096, 128, 128, 1), element_size=2)

        cfg = _FakeKVCacheConfig(
            num_blocks=10,
            kv_cache_tensors=[],
            kv_cache_groups=[
                _FakeGroup(
                    layer_names=["qsa.compressed", "regular.attn"],
                    kv_cache_spec=_FakeUniformSpecs(
                        {
                            "qsa.compressed": _FakeAttentionSpec(40960, 49152),
                            "regular.attn": _FakeAttentionSpec(8192, 8192),
                        }
                    ),
                )
            ],
        )
        worker = mod.AscendOffloadingConnectorWorker(cfg)
        raw_caches = {"qsa.compressed": qsa_comp_tensor, "regular.attn": factor1_tensor}
        worker.register_kv_caches(raw_caches)

        self.assertEqual(len(orig_register_calls), 1)
        passed = orig_register_calls[0]
        # Original dict untouched; factor>1 wrapped as 1-tuple; factor==1 left as Tensor
        self.assertIs(raw_caches["qsa.compressed"], qsa_comp_tensor)
        self.assertEqual(passed["qsa.compressed"], (qsa_comp_tensor,))
        self.assertIs(passed["regular.attn"], factor1_tensor)

    def test_connector_init_aggregates_multi_tensor_sizing_and_restores_config(self):
        mod, _, _, orig_init_calls = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        orig_cfg = _FakeKVCacheConfig(
            num_blocks=186,
            kv_cache_tensors=[_FakeTensorCfg(size=1000), _FakeTensorCfg(size=2500), _FakeTensorCfg(size=500)],
        )
        conn = mod.AscendOffloadingConnector("vllm_cfg", "role", orig_cfg)
        self.assertEqual(len(orig_init_calls), 1)
        # Sizing config passed to super().__init__ saw aggregated size in tensors[0]
        self.assertEqual(orig_init_calls[0].kv_cache_tensors[0].size, 4000)
        # Stored configs restored to original un-mutated kv_cache_config on connector, scheduler, AND worker
        self.assertIs(conn._kv_cache_config, orig_cfg)
        self.assertIs(conn.connector_scheduler.kv_cache_config, orig_cfg)
        self.assertIs(conn.connector_worker.kv_cache_config, orig_cfg)
        self.assertEqual(orig_cfg.kv_cache_tensors[0].size, 1000)

    def test_connector_init_skips_mutation_when_hisparse_host_num_blocks_set(self):
        mod, _, _, orig_init_calls = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        orig_cfg = _FakeKVCacheConfig(
            num_blocks=186,
            kv_cache_tensors=[_FakeTensorCfg(size=1000), _FakeTensorCfg(size=2500)],
            hisparse_host_num_blocks=64,
        )
        conn = mod.AscendOffloadingConnector("vllm_cfg", "role", orig_cfg)
        self.assertEqual(len(orig_init_calls), 1)
        self.assertIs(orig_init_calls[0], orig_cfg)
        self.assertEqual(orig_init_calls[0].kv_cache_tensors[0].size, 1000)
        self.assertIs(conn.connector_worker.kv_cache_config, orig_cfg)

    def test_register_kv_caches_supports_private_kv_cache_config_fallback(self):
        mod, _, orig_register_calls, _ = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        qsa_comp_tensor = _FakeTensor((50, 32, 1, 128), (4096, 128, 128, 1), element_size=2)
        cfg = _FakeKVCacheConfig(
            num_blocks=10,
            kv_cache_tensors=[],
            kv_cache_groups=[
                _FakeGroup(
                    layer_names=["qsa.compressed"],
                    kv_cache_spec=_FakeAttentionSpec(40960, 49152),
                )
            ],
        )
        worker = mod.AscendOffloadingConnectorWorker(cfg, use_private_attr=True)
        worker.register_kv_caches({"qsa.compressed": qsa_comp_tensor})
        self.assertEqual(len(orig_register_calls), 1)
        self.assertEqual(orig_register_calls[0]["qsa.compressed"], (qsa_comp_tensor,))

    def test_edge_cases_delegate_to_upstream_without_errors(self):
        mod, orig_canon_calls, _, _ = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        storage = _FakeStorage(0x300000)
        part_elems = 128 * 1 * 512
        k_view = _FakeTensor(
            (50, 128, 1, 512), (2 * part_elems, 512, 512, 1), element_size=2, storage=storage, storage_offset=0
        )
        v_view = _FakeTensor(
            (50, 128, 1, 512),
            (2 * part_elems, 512, 512, 1),
            element_size=2,
            storage=storage,
            storage_offset=part_elems,
        )

        # 1) unpadded_page_size_bytes == 0 and num_blocks <= 0 must not crash (no ZeroDivisionError)
        self.assertEqual(mod._canonicalize_split_cache((k_view, v_view), 10, 0)[0][0], "ORIG_CANON")
        self.assertEqual(mod._canonicalize_split_cache((k_view, v_view), 0, 5 * 2 * part_elems * 2)[0][0], "ORIG_CANON")

        # 2) 0-D tensor must not raise IndexError
        scalar_a = _FakeTensor((), (), element_size=2, storage=storage, storage_offset=0)
        scalar_b = _FakeTensor((), (), element_size=2, storage=storage, storage_offset=1)
        self.assertEqual(mod._canonicalize_split_cache((scalar_a, scalar_b), 10, 4)[0][0], "ORIG_CANON")

        # 3) Full-view containment passthrough: full_view already spans both k_view and v_view
        full_view = _FakeTensor(
            (50, 2, 128, 1, 512),
            (2 * part_elems, part_elems, 512, 512, 1),
            element_size=2,
            storage=storage,
            storage_offset=0,
        )
        self.assertEqual(
            mod._canonicalize_split_cache((full_view, k_view, v_view), 10, 5 * 2 * part_elems * 2)[0][0],
            "ORIG_CANON",
        )

        # 4) Non-contiguous tail (transposed inner dims) must fall back to upstream
        k_noncontig = _FakeTensor(
            (50, 128, 512), (2 * part_elems, 1, 128), element_size=2, storage=storage, storage_offset=0
        )
        v_noncontig = _FakeTensor(
            (50, 128, 512), (2 * part_elems, 1, 128), element_size=2, storage=storage, storage_offset=part_elems
        )
        self.assertEqual(
            mod._canonicalize_split_cache((k_noncontig, v_noncontig), 10, 5 * 2 * part_elems * 2)[0][0],
            "ORIG_CANON",
        )
        self.assertEqual(len(orig_canon_calls), 5)

    def test_none_attributes_do_not_raise_type_error(self):
        mod, _, orig_register_calls, orig_init_calls = self._make_fake_connector_module()
        self.helper.patch_native_kv_offload(mod, is_rank0_fn=lambda: False)

        # Explicit None unpadded_page_size_bytes on AttentionSpec must not raise TypeError
        qsa_tensor = _FakeTensor((50, 32, 1, 128), (4096, 128, 128, 1), element_size=2)
        cfg_none_page = _FakeKVCacheConfig(
            num_blocks=10,
            kv_cache_tensors=None,
            kv_cache_groups=[
                _FakeGroup(
                    layer_names=["qsa.none_page"],
                    kv_cache_spec=_FakeAttentionSpec(None, 49152),
                )
            ],
        )
        worker = mod.AscendOffloadingConnectorWorker(cfg_none_page)
        worker.register_kv_caches({"qsa.none_page": qsa_tensor})
        self.assertEqual(len(orig_register_calls), 1)
        self.assertIs(orig_register_calls[0]["qsa.none_page"], qsa_tensor)

        # Explicit None kv_cache_tensors / num_blocks / kv_cache_config on connector init
        cfg_none_fields = _FakeKVCacheConfig(num_blocks=None, kv_cache_tensors=None)
        conn1 = mod.AscendOffloadingConnector("vllm_cfg", "role", cfg_none_fields)
        conn2 = mod.AscendOffloadingConnector("vllm_cfg", "role", None)
        self.assertEqual(len(orig_init_calls), 2)
        self.assertIs(conn1.connector_worker.kv_cache_config, cfg_none_fields)
        self.assertIsNone(conn2.connector_worker.kv_cache_config)


if __name__ == "__main__":
    unittest.main()
