"""Offline unit & loopback protocol tests for CANN vLLM-Ascend HCCL RoCE PD.

Stdlib-only (runs without PyTorch, NPU hardware, or CANN toolchain via
``make test-runner-image-scripts``).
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
PD_DIR = RUNNER_DIR / "cann" / "vllm-ascend-pd"
SGLANG_PD_DIR = RUNNER_DIR / "cann" / "sglang-ascend-pd"


def _load(path: Path, name: str):
    spec = importlib.util.spec_from_file_location(name, str(path))
    assert spec is not None and spec.loader is not None
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class _MockPipelinedHcclLib:
    """In-memory two-sided HCCL mock pairing pipelined multi-slab send/recv calls."""

    def __init__(self):
        self._lock = threading.Lock()
        self._cond = threading.Condition(self._lock)
        self._next_dev = 100
        self._next_peer = 1000
        self.destroyed_peers: list[int] = []
        self.destroyed_devs: list[int] = []
        self.transfers: list[tuple[list[int], list[int], list[int], list[int]]] = []
        self._send_q: list[tuple[list[int], list[int], list[int]]] = []
        self._recv_q: list[tuple[list[int], list[int], list[int]]] = []

    def hccl_kv_device_init(self, device_id: int, stage_bytes: int):
        with self._lock:
            self._next_dev += 1
            return self._next_dev

    def hccl_kv_device_destroy(self, dev):
        with self._lock:
            self.destroyed_devs.append(dev)

    def hccl_kv_get_root_info(self, device_id: int, out_buf, out_size_ptr):
        payload = b"MOCK_VLLM_HCCL_ROOT_INFO_9876543210"
        ctypes.memmove(out_buf, payload, len(payload))
        out_size_ptr._obj.value = len(payload)
        return 0

    def hccl_kv_peer_init(self, dev, my_rank: int, root_bytes: bytes):
        assert my_rank in (0, 1)
        assert root_bytes.startswith(b"MOCK_VLLM_HCCL_ROOT_INFO")
        with self._lock:
            self._next_peer += 1
            return self._next_peer

    def hccl_kv_peer_destroy(self, peer):
        with self._lock:
            self.destroyed_peers.append(peer)

    def hccl_kv_send_slabs(self, peer, ptrs, lens, slab_counts, num_slabs: int, out_copies_ptr) -> int:
        counts = [slab_counts[k] for k in range(num_slabs)]
        total = sum(counts)
        s_ptrs = [ptrs[i] for i in range(total)]
        s_lens = [lens[i] for i in range(total)]
        if out_copies_ptr:
            out_copies_ptr._obj.value = total
        with self._cond:
            self._send_q.append((s_ptrs, s_lens, counts))
            self._cond.notify_all()
            while not self._recv_q:
                self._cond.wait(timeout=5.0)
            d_ptrs, d_lens, d_counts = self._recv_q.pop(0)
            assert s_lens == d_lens, f"send/recv lens mismatch: {s_lens} != {d_lens}"
            assert counts == d_counts, f"send/recv slab_counts mismatch: {counts} != {d_counts}"
            self.transfers.append((s_ptrs, d_ptrs, s_lens, counts))
        return 0

    def hccl_kv_recv_slabs(self, peer, ptrs, lens, slab_counts, num_slabs: int, out_copies_ptr) -> int:
        counts = [slab_counts[k] for k in range(num_slabs)]
        total = sum(counts)
        d_ptrs = [ptrs[i] for i in range(total)]
        d_lens = [lens[i] for i in range(total)]
        if out_copies_ptr:
            out_copies_ptr._obj.value = total
        with self._cond:
            self._recv_q.append((d_ptrs, d_lens, counts))
            self._cond.notify_all()
            while not self._send_q:
                self._cond.wait(timeout=5.0)
            s_ptrs, s_lens, s_counts = self._send_q.pop(0)
            assert s_lens == d_lens, f"recv/send lens mismatch: {s_lens} != {d_lens}"
            assert s_counts == counts, f"recv/send slab_counts mismatch: {s_counts} != {counts}"
        return 0


class _FakeArray:
    """Minimal stand-in for numpy.ndarray with .tolist()."""

    def __init__(self, values: list[int]):
        self._values = values

    def tolist(self) -> list[int]:
        return list(self._values)


class TestCannVllmAscendPD(unittest.TestCase):
    def test_required_files_compile_have_no_leaks_and_share_cpp(self):
        expected = [
            PD_DIR / "README.md",
            PD_DIR / "hccl_kv_te.cpp",
            PD_DIR / "hccl_roce_transfer_engine.py",
            PD_DIR / "install_vllm_ascend_pd.py",
        ]
        for path in expected:
            self.assertTrue(path.is_file(), f"Missing {path}")

        self.assertEqual(
            (PD_DIR / "hccl_kv_te.cpp").read_bytes(),
            (SGLANG_PD_DIR / "hccl_kv_te.cpp").read_bytes(),
            "vllm-ascend-pd/hccl_kv_te.cpp must stay identical to sglang-ascend-pd/hccl_kv_te.cpp",
        )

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

    def test_session_parsing_and_interleaved_coalescing(self):
        te = _load(PD_DIR / "hccl_roce_transfer_engine.py", "gw_vllm_hccl_te_parse")
        self.assertEqual(te.parse_session_host_port("198.51.100.32:41234"), ("198.51.100.32", 41234))
        self.assertEqual(te.parse_session_host_port("198.51.100.32:41234_rank0"), ("198.51.100.32", 41234))
        self.assertEqual(te.parse_session_host_port("[2001:db8::2]:41234"), ("2001:db8::2", 41234))
        self.assertEqual(te.format_session_id("2001:db8::2", 41234), "[2001:db8::2]:41234")
        with self.assertRaises(ValueError):
            te.parse_session_host_port("missing-port")

        # Simulate vLLM-Ascend's interleaved per-block / per-layer order:
        # 4 layers x 8 contiguous blocks of 4 bytes = 32 raw slices -> should collapse to 4 merged slices!
        raw_s, raw_d, raw_l = [], [], []
        for blk in range(8):
            for layer in range(4):
                raw_s.append(0x100000 + layer * 0x1000 + blk * 4)
                raw_d.append(0x200000 + layer * 0x1000 + blk * 4)
                raw_l.append(4)
        all_s, all_d, all_l, slab_counts, merged_n = te.sort_coalesce_and_pack(
            raw_d, raw_s, raw_l, slot_bytes=48
        )
        self.assertEqual(merged_n, 4)
        self.assertEqual(sum(all_l), 32 * 4)
        # 4 merged slices of 32 bytes each (128 bytes total) into 48-byte slabs => 3 slabs (48, 48, 32)
        self.assertEqual(len(slab_counts), 3)
        self.assertEqual(sum(slab_counts), len(all_s))
        idx = 0
        slab_bytes = []
        for cnt in slab_counts:
            slab_bytes.append(sum(all_l[idx : idx + cnt]))
            idx += cnt
        self.assertEqual(slab_bytes, [48, 48, 32])

    def test_pipelined_read_loopback_and_disconnect(self):
        te = _load(PD_DIR / "hccl_roce_transfer_engine.py", "gw_vllm_hccl_te_loopback")
        mock_lib = _MockPipelinedHcclLib()
        prefill = te.HcclReadTransferEngine(
            "127.0.0.1", "0", native_lib=mock_lib, stage_bytes=32, bind_host="127.0.0.1"
        )
        decode = te.HcclReadTransferEngine(
            "127.0.0.1", "0", native_lib=mock_lib, stage_bytes=32, bind_host="127.0.0.1"
        )
        try:
            self.assertGreater(prefill.get_rpc_port(), 0)
            self.assertEqual(decode.register_memory(0x1000, 64), 0)
            self.assertEqual(decode.unregister_memory(0x1000), 0)
            session = prefill.get_session_id()
            # stage_bytes=32 => slot_bytes=16. 24 + 8 = 32 bytes -> 2 slabs of 16 bytes each.
            rc = decode.batch_transfer_sync_read(
                session,
                [0x12C000020000, 0x12C000030000],
                [0x12C000000000, 0x12C000010000],
                [24, 8],
            )
            self.assertEqual(rc, 0)
            self.assertEqual(len(mock_lib.transfers), 1)
            _, _, lens, counts = mock_lib.transfers[0]
            self.assertEqual(lens, [16, 8, 8])
            self.assertEqual(counts, [1, 2])

            # Second call via array API reuses the established HCCL peer communicator.
            rc2 = decode.batch_transfer_sync_read_arrays(
                session,
                _FakeArray([0x12C000040000]),
                _FakeArray([0x12C000050000]),
                _FakeArray([12]),
            )
            self.assertEqual(rc2, 0)
            self.assertEqual(len(mock_lib.transfers), 2)

            # disconnect_all_peers cleans up active peer communicators (L1/L2 sleep/wake).
            self.assertEqual(decode.disconnect_all_peers(), 0)
            self.assertGreaterEqual(len(mock_lib.destroyed_peers), 1)
        finally:
            decode.close()
            prefill.close()
        self.assertEqual(len(mock_lib.destroyed_devs), 2)

    def test_installer_applies_anchors_and_is_idempotent(self):
        inst = _load(PD_DIR / "install_vllm_ascend_pd.py", "gw_install_vllm_ascend_pd")
        for has_init_args in (False, True):
            with tempfile.TemporaryDirectory() as tmpdir:
                root = Path(tmpdir) / "vllm_ascend"
                te_path = root / "distributed/kv_transfer/utils/mooncake_transfer_engine.py"
                conn_path = root / "distributed/kv_transfer/kv_p2p/mooncake_connector.py"
                te_path.parent.mkdir(parents=True, exist_ok=True)
                conn_path.parent.mkdir(parents=True, exist_ok=True)
                init_args_line = "        self.initialization_args = None\n" if has_init_args else ""
                te_path.write_text(
                    "from __future__ import annotations\n\nimport threading\n\n"
                    "class GlobalTE:\n"
                    "    def __init__(self):\n"
                    "        self.transfer_engine = None\n"
                    f"{init_args_line}"
                    "        self._initialization_attempted = False\n"
                    "        self.transfer_engine_lock = threading.Lock()\n\n"
                    "    def get_transfer_engine(self, hostname: str, device_name: str | None):\n"
                    "        if self.transfer_engine is None:\n"
                    "            with self.transfer_engine_lock:\n"
                    "                if self.transfer_engine is None:\n"
                    + inst.TE_FACTORY_ANCHOR
                    + "\n                    return None\n"
                    "        return self.transfer_engine\n",
                    encoding="utf-8",
                )
                conn_path.write_text(
                    "from typing import Any\n" + inst.CONNECTOR_IMPORT_ANCHOR + "\n\nclass C:\n    pass\n",
                    encoding="utf-8",
                )

                inst.install(root, skip_native_build=True)
                # Second call must be idempotent.
                inst.install(root, skip_native_build=True)

                self.assertTrue((root / "distributed/kv_transfer/utils/hccl_roce_transfer_engine.py").is_file())
                te_src = te_path.read_text(encoding="utf-8")
                self.assertIn("VLLM_ASCEND_PD_HCCL", te_src)
                self.assertIn("import os", te_src)
                conn_src = conn_path.read_text(encoding="utf-8")
                self.assertIn("optional when VLLM_ASCEND_PD_HCCL=1", conn_src)


if __name__ == "__main__":
    unittest.main()
