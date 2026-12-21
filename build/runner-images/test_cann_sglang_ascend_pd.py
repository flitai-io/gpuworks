"""Offline unit & loopback protocol tests for CANN SGLang Ascend PD (HCCL RoCE + Triton JIT fixes).

Stdlib-only (runs without PyTorch, NPU hardware, or CANN toolchain via `make test-runner-image-scripts`).
"""
from __future__ import annotations

import ast
import ctypes
import importlib.util
from pathlib import Path
import py_compile
import re
import tempfile
import threading
import unittest

RUNNER_DIR = Path(__file__).resolve().parent
PD_DIR = RUNNER_DIR / "cann" / "sglang-ascend-pd"


def _load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, str(path))
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class _MockHcclLib:
    """In-memory two-sided HCCL mock that pairs send/recv batches by rank and verifies byte counts."""

    def __init__(self):
        self._lock = threading.Lock()
        self._next_dev = 100
        self._next_peer = 1000
        self.destroyed_peers: list[int] = []
        self.transfers: list[tuple[list[int], list[int], list[int]]] = []
        self._send_q: list[tuple[list[int], list[int]]] = []
        self._recv_q: list[tuple[list[int], list[int]]] = []
        self._cond = threading.Condition(self._lock)

    def hccl_kv_device_init(self, device_id: int, stage_bytes: int):
        with self._lock:
            self._next_dev += 1
            return self._next_dev

    def hccl_kv_device_destroy(self, dev):
        return None

    def hccl_kv_get_root_info(self, device_id: int, out_buf, out_size_ptr):
        payload = b"MOCK_HCCL_ROOT_INFO_1234567890"
        ctypes.memmove(out_buf, payload, len(payload))
        out_size_ptr._obj.value = len(payload)
        return 0

    def hccl_kv_peer_init(self, dev, my_rank: int, root_bytes: bytes):
        assert my_rank in (0, 1)
        assert root_bytes.startswith(b"MOCK_HCCL_ROOT_INFO")
        with self._lock:
            self._next_peer += 1
            return self._next_peer

    def hccl_kv_peer_destroy(self, peer):
        with self._lock:
            self.destroyed_peers.append(peer)

    def hccl_kv_send_batch(self, peer, ptrs, lens, n: int) -> int:
        s_ptrs = [ptrs[i] for i in range(n)]
        s_lens = [lens[i] for i in range(n)]
        with self._cond:
            self._send_q.append((s_ptrs, s_lens))
            self._cond.notify_all()
            while not self._recv_q:
                self._cond.wait(timeout=5.0)
            d_ptrs, d_lens = self._recv_q.pop(0)
            assert s_lens == d_lens, f"send/recv len mismatch: {s_lens} != {d_lens}"
            self.transfers.append((s_ptrs, d_ptrs, s_lens))
        return 0

    def hccl_kv_recv_batch(self, peer, ptrs, lens, n: int) -> int:
        d_ptrs = [ptrs[i] for i in range(n)]
        d_lens = [lens[i] for i in range(n)]
        with self._cond:
            self._recv_q.append((d_ptrs, d_lens))
            self._cond.notify_all()
            while not self._send_q:
                self._cond.wait(timeout=5.0)
            s_ptrs, s_lens = self._send_q.pop(0)
            assert s_lens == d_lens, f"recv/send len mismatch: {s_lens} != {d_lens}"
        return 0


class TestCannSglangAscendPD(unittest.TestCase):
    def test_required_files_compile_and_have_no_leaks(self):
        expected = [
            PD_DIR / "README.md",
            PD_DIR / "hccl_kv_te.cpp",
            PD_DIR / "ascend_hccl_transfer_engine.py",
            PD_DIR / "install_ascend_pd.py",
        ]
        for path in expected:
            self.assertTrue(path.is_file(), f"Missing {path}")

        ip_re = re.compile(r"\b(?:172\.(?:1[6-9]|2\d|3[01])|10\.\d+|192\.168)\.\d+\.\d+\b")
        home_re = re.compile(r"/home/[a-zA-Z0-9._-]+/")
        with tempfile.TemporaryDirectory() as tmpdir:
            for path in expected:
                text = path.read_text(encoding="utf-8")
                self.assertIsNone(ip_re.search(text), f"Private IP leaked in {path}")
                self.assertIsNone(home_re.search(text), f"Local path leaked in {path}")
                if path.suffix == ".py":
                    py_compile.compile(str(path), str(Path(tmpdir) / f"{path.stem}.pyc"), doraise=True)
                    ast.parse(text, filename=str(path))

    def test_session_parsing_and_slab_packing(self):
        te = _load(PD_DIR / "ascend_hccl_transfer_engine.py", "gw_ascend_hccl_te_parse")
        self.assertEqual(te.parse_session_host_port("198.51.100.31:41234"), ("198.51.100.31", 41234))
        self.assertEqual(te.parse_session_host_port("198.51.100.31:41234_rank0"), ("198.51.100.31", 41234))
        self.assertEqual(te.parse_session_host_port("[2001:db8::1]:41234"), ("2001:db8::1", 41234))
        self.assertEqual(te.format_session_id("2001:db8::1", 41234), "[2001:db8::1]:41234")
        with self.assertRaises(ValueError):
            te.parse_session_host_port("bad-session")

        # 25-byte block + 5-byte block packed into 10-byte slabs => 10, 10, (5+5)
        slabs = te.pack_slabs([1000, 2000], [5000, 6000], [25, 5], max_slab_bytes=10)
        self.assertEqual(
            slabs,
            [
                ([1000], [5000], [10]),
                ([1010], [5010], [10]),
                ([1020, 2000], [5020, 6000], [5, 5]),
            ],
        )

    def test_dynamic_peer_handshake_and_transfer_loopback(self):
        te = _load(PD_DIR / "ascend_hccl_transfer_engine.py", "gw_ascend_hccl_te_loopback")
        mock_lib = _MockHcclLib()
        decode = te.AscendHcclTransferEngine("127.0.0.1", 0, "decode", native_lib=mock_lib, stage_bytes=16)
        prefill = te.AscendHcclTransferEngine("127.0.0.1", 0, "prefill", native_lib=mock_lib, stage_bytes=16)
        try:
            self.assertGreater(decode.rpc_port, 0)
            self.assertTrue(decode.get_session_id().startswith("127.0.0.1:"))
            rc = prefill.batch_transfer_sync(
                decode.get_session_id(),
                [0x12C000000000, 0x12C000010000],
                [0x12C000020000, 0x12C000030000],
                [24, 8],
            )
            self.assertEqual(rc, 0)
            # 24 + 8 bytes with stage_bytes=16 => slab 1: [16], slab 2: [8, 8]
            self.assertEqual(len(mock_lib.transfers), 2)
            self.assertEqual(mock_lib.transfers[0][2], [16])
            self.assertEqual(mock_lib.transfers[1][2], [8, 8])
            # Second transfer reuses established peer communicator
            rc2 = prefill.transfer_sync(decode.get_session_id(), 0x12C000040000, 0x12C000050000, 12)
            self.assertEqual(rc2, 0)
            self.assertEqual(len(mock_lib.transfers), 3)
        finally:
            prefill.close()
            decode.close()
        self.assertGreaterEqual(len(mock_lib.destroyed_peers), 1)

    def test_installer_applies_anchors_and_is_idempotent(self):
        inst = _load(PD_DIR / "install_ascend_pd.py", "gw_install_ascend_pd")
        with tempfile.TemporaryDirectory() as tmpdir:
            root = Path(tmpdir)
            sgl = root / "sglang"
            knpu = root / "sgl_kernel_npu"
            files = {
                sgl / "srt/disaggregation/ascend/transfer_engine.py": (
                    "import os\nclass MooncakeTransferEngine: pass\nclass DisaggregationMode: pass\n\n"
                    + inst.TRANSFER_ENGINE_ANCHOR
                    + "\n        pass\n"
                ),
                sgl / "srt/hardware_backend/npu/allocator_npu.py": (
                    "import torch\n\ndef f(num_new_pages_item):\n"
                    + inst.ALLOCATOR_BRANCH_ANCHOR
                    + "\n            return 1\n        return 2\n"
                ),
                sgl / "kernels/ops/memory/common.py": (
                    "import triton\n\n" + inst.WRITE_REQ_ANCHOR + "\n    req_pool_indices,\n):\n    pass\n"
                ),
                sgl / "kernels/ops/attention/position.py": (
                    "import triton\n\n" + inst.COMPUTE_POS_ANCHOR + "\n    positions,\n):\n    pass\n"
                ),
                knpu / "norm/split_qkv_rmsnorm_rope.py": (
                    "import triton\n\n" + inst.ROPE_ANCHOR + "\n    batch_size,\n):\n    pass\n"
                ),
            }
            for p, content in files.items():
                p.parent.mkdir(parents=True, exist_ok=True)
                p.write_text(content, encoding="utf-8")

            inst.install(sgl, knpu, skip_native_build=True)
            # Second call must be idempotent
            inst.install(sgl, knpu, skip_native_build=True)

            self.assertTrue((sgl / "srt/disaggregation/ascend/hccl_transfer_engine.py").is_file())
            self.assertIn("SGLANG_ASCEND_PD_HCCL", (sgl / "srt/disaggregation/ascend/transfer_engine.py").read_text())
            self.assertIn("SGLANG_ASCEND_TRITON_ALLOC_EXTEND", (sgl / "srt/hardware_backend/npu/allocator_npu.py").read_text())
            self.assertIn('do_not_specialize=["batch_size"]', (knpu / "norm/split_qkv_rmsnorm_rope.py").read_text())
            self.assertIn("do_not_specialize=[", (sgl / "kernels/ops/memory/common.py").read_text())
            self.assertIn("do_not_specialize=[", (sgl / "kernels/ops/attention/position.py").read_text())


if __name__ == "__main__":
    unittest.main()
