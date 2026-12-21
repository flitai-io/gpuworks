"""Pipelined, coalesced CANN HCCL RoCE KV transfer engine for vLLM-Ascend PD.

Opt-in via ``VLLM_ASCEND_PD_HCCL=1`` (pdmode ``vllm-ascend-hccl``).

Replaces Mooncake's ``AscendDirectTransport`` (ADXL) behind
``vllm_ascend.distributed.kv_transfer.utils.mooncake_transfer_engine.GlobalTE``
with direct two-sided CANN ``HcclSend``/``HcclRecv`` over double-buffered HBM
staging slabs (``2 x 32 MiB`` default) and independent contiguous-run
coalescing on both Prefill and Decode.

Why:
- Mooncake ADXL (``roce_mode=0``) stalls 4.38-4.73s per KV pull under
  concurrent prefill or active decode on Ascend 910B4.
- Two-sided ``HcclSend``/``HcclRecv`` over native CANN ``libhccl.so`` eliminates
  the stall completely (~12.3-12.6 GB/s sustained, 50x faster active-decode KV
  pull, 4.97x concurrent 4K prefill throughput, zero ``mooncake-transfer-engine``
  dependency).
- Sorting by remote source address + coalescing contiguous ``(src, dst)`` runs +
  2-stream double-buffered pipelining with a single request-level TCP descriptor
  and ACK keeps single-request cold prefill within ~1% of uncontended ADXL.
"""

from __future__ import annotations

import ctypes
import logging
import os
import socket
import struct
import threading
import time
from typing import Any, Sequence

logger = logging.getLogger(__name__)

DEFAULT_LIB_PATH = "/opt/gpuworks/vllm-ascend-pd/libhccl_kv_te.so"
DEFAULT_STAGE_MB = 64
_HANDSHAKE_MAGIC = 0x48434B57  # "HCKW" pipelined multi-slab protocol


def _set_npu_device(device_id: int) -> None:
    try:
        import torch

        if hasattr(torch, "npu"):
            torch.npu.set_device(device_id)
    except Exception:
        pass


def _current_npu_device(device_name: str | None) -> int:
    if device_name is not None and str(device_name).strip() != "":
        raw = str(device_name).strip()
        if ":" in raw:
            raw = raw.rsplit(":", 1)[1]
        try:
            return int(raw)
        except ValueError:
            pass
    try:
        import torch

        if hasattr(torch, "npu"):
            return int(torch.npu.current_device())
    except Exception:
        pass
    return 0


def _recv_exact(sock: socket.socket, n: int) -> bytes:
    buf = bytearray()
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise ConnectionError("peer closed HCCL KV control socket")
        buf.extend(chunk)
    return bytes(buf)


def parse_session_host_port(session_id: str) -> tuple[str, int]:
    """Parse IPv4/IPv6 ``host:port`` or ``host:port_suffix`` session identifiers."""
    if session_id.startswith("["):
        end = session_id.find("]")
        if end < 0 or end + 2 > len(session_id) or session_id[end + 1] != ":":
            raise ValueError(f"invalid IPv6 session_id: {session_id!r}")
        host = session_id[1:end]
        port_part = session_id[end + 2 :]
    else:
        if ":" not in session_id:
            raise ValueError(f"invalid session_id: {session_id!r}")
        host, port_part = session_id.rsplit(":", 1)
    port = int(port_part.split("_", 1)[0])
    return host, port


def format_session_id(hostname: str, port: int) -> str:
    if ":" in hostname and not hostname.startswith("["):
        return f"[{hostname}]:{port}"
    return f"{hostname}:{port}"


def sort_coalesce_and_pack(
    local_dst_ptrs: Sequence[int],
    remote_src_ptrs: Sequence[int],
    lengths: Sequence[int],
    slot_bytes: int,
) -> tuple[list[int], list[int], list[int], list[int], int]:
    """Sort slices by remote source address, coalesce contiguous runs, and pack into slabs.

    Sorting by ``remote_src_ptr`` groups interleaved per-block/per-layer KV slices
    by tensor so sequential blocks become contiguous on the sender (and typically
    on the receiver as well), collapsing thousands of 256 KiB slices into tens of
    multi-megabyte runs before serializing over TCP.
    """
    if slot_bytes <= 0:
        raise ValueError(f"slot_bytes must be positive, got {slot_bytes}")
    triples = sorted(zip(remote_src_ptrs, local_dst_ptrs, lengths), key=lambda t: t[0])

    merged_s: list[int] = []
    merged_d: list[int] = []
    merged_l: list[int] = []
    for s_raw, d_raw, l_raw in triples:
        s, d, length = int(s_raw), int(d_raw), int(l_raw)
        if length <= 0:
            continue
        if merged_s and s == merged_s[-1] + merged_l[-1] and d == merged_d[-1] + merged_l[-1]:
            merged_l[-1] += length
        else:
            merged_s.append(s)
            merged_d.append(d)
            merged_l.append(length)

    all_s: list[int] = []
    all_d: list[int] = []
    all_l: list[int] = []
    slab_counts: list[int] = []
    cur_cnt = 0
    cur_bytes = 0
    for s, d, length in zip(merged_s, merged_d, merged_l):
        rem = length
        off = 0
        while rem > 0:
            avail = slot_bytes - cur_bytes
            if avail == 0:
                slab_counts.append(cur_cnt)
                cur_cnt = 0
                cur_bytes = 0
                avail = slot_bytes
            chunk = rem if rem <= avail else avail
            all_s.append(s + off)
            all_d.append(d + off)
            all_l.append(chunk)
            cur_cnt += 1
            cur_bytes += chunk
            off += chunk
            rem -= chunk
    if cur_cnt > 0:
        slab_counts.append(cur_cnt)
    return all_s, all_d, all_l, slab_counts, len(merged_s)


def _load_native_lib(lib_path: str) -> ctypes.CDLL:
    lib = ctypes.CDLL(lib_path)
    lib.hccl_kv_device_init.argtypes = [ctypes.c_int, ctypes.c_size_t]
    lib.hccl_kv_device_init.restype = ctypes.c_void_p
    lib.hccl_kv_device_destroy.argtypes = [ctypes.c_void_p]
    lib.hccl_kv_device_destroy.restype = None
    lib.hccl_kv_get_root_info.argtypes = [ctypes.c_int, ctypes.c_void_p, ctypes.POINTER(ctypes.c_int)]
    lib.hccl_kv_get_root_info.restype = ctypes.c_int
    lib.hccl_kv_peer_init.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_void_p]
    lib.hccl_kv_peer_init.restype = ctypes.c_void_p
    lib.hccl_kv_peer_destroy.argtypes = [ctypes.c_void_p]
    lib.hccl_kv_peer_destroy.restype = None
    lib.hccl_kv_send_slabs.argtypes = [
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_int32),
        ctypes.c_int,
        ctypes.POINTER(ctypes.c_int),
    ]
    lib.hccl_kv_send_slabs.restype = ctypes.c_int
    lib.hccl_kv_recv_slabs.argtypes = [
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_int32),
        ctypes.c_int,
        ctypes.POINTER(ctypes.c_int),
    ]
    lib.hccl_kv_recv_slabs.restype = ctypes.c_int
    return lib


class HcclReadTransferEngine:
    """Drop-in ``TransferEngine`` replacement for vLLM-Ascend ``MooncakeConnectorV1``.

    Every worker opens a TCP listener so Prefill ranks serve remote KV reads from
    any Decode rank over dynamically initialized 2-rank HCCL RoCE communicators.
    """

    def __init__(
        self,
        hostname: str = "0.0.0.0",
        device_name: str | None = None,
        *,
        native_lib: Any = None,
        stage_bytes: int | None = None,
        bind_host: str = "0.0.0.0",
    ):
        self.hostname = hostname
        self.device_id = _current_npu_device(device_name)
        if stage_bytes is None:
            stage_mb = int(os.environ.get("VLLM_ASCEND_PD_HCCL_STAGE_MB", str(DEFAULT_STAGE_MB)))
            stage_bytes = max(2, stage_mb) * 1024 * 1024
        self._stage_bytes = int(stage_bytes)
        slot = self._stage_bytes // 2
        self._slot_bytes = slot if slot > 0 else self._stage_bytes

        if native_lib is None:
            lib_path = os.environ.get("VLLM_ASCEND_PD_HCCL_LIB", DEFAULT_LIB_PATH)
            self._lib = _load_native_lib(lib_path)
        else:
            self._lib = native_lib

        _set_npu_device(self.device_id)
        self._dev = self._lib.hccl_kv_device_init(self.device_id, self._stage_bytes)
        if not self._dev:
            raise RuntimeError(f"hccl_kv_device_init(dev={self.device_id}, stage={self._stage_bytes}) failed")

        self._closed = False
        self._stage_lock = threading.Lock()
        self._peers_lock = threading.Lock()
        self._peers: dict[str, tuple[socket.socket, Any]] = {}
        self._last_stats: tuple[int, int, int, int] | None = None

        self._srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        self._srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self._srv.bind((bind_host, 0))
        self._srv.listen(32)
        self._rpc_port = int(self._srv.getsockname()[1])
        self._accept_thread = threading.Thread(
            target=self._accept_loop,
            daemon=True,
            name="vllm-hccl-kv-srv",
        )
        self._accept_thread.start()
        logger.info(
            "[VLLM-HCCL-KV] Ready host=%s device=%d rpc_port=%d stage=2x%dMiB",
            self.hostname,
            self.device_id,
            self._rpc_port,
            max(1, self._slot_bytes // (1024 * 1024)),
        )

    def initialize(self, *args: Any, **kwargs: Any) -> int:
        return 0

    def get_rpc_port(self) -> int:
        return self._rpc_port

    def get_session_id(self) -> str:
        return format_session_id(self.hostname, self._rpc_port)

    def register_memory(self, *args: Any, **kwargs: Any) -> int:
        return 0

    def batch_register_memory(self, *args: Any, **kwargs: Any) -> int:
        return 0

    def unregister_memory(self, *args: Any, **kwargs: Any) -> int:
        return 0

    def batch_unregister_memory(self, *args: Any, **kwargs: Any) -> int:
        return 0

    def disconnect_all_peers(self) -> int:
        with self._peers_lock:
            entries = list(self._peers.values())
            self._peers.clear()
        for sock, peer_ctx in entries:
            try:
                sock.close()
            except Exception:
                pass
            if peer_ctx:
                self._lib.hccl_kv_peer_destroy(peer_ctx)
        return 0

    def close(self) -> None:
        if self._closed:
            return
        self._closed = True
        try:
            self._srv.close()
        except Exception:
            pass
        self.disconnect_all_peers()
        if self._dev:
            dev = self._dev
            self._dev = None
            self._lib.hccl_kv_device_destroy(dev)

    def _accept_loop(self) -> None:
        while not self._closed:
            try:
                conn, addr = self._srv.accept()
            except OSError:
                break
            conn.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            threading.Thread(
                target=self._serve_reader,
                args=(conn, addr),
                daemon=True,
                name="vllm-hccl-kv-reader",
            ).start()

    def _serve_reader(self, conn: socket.socket, addr: Any) -> None:
        peer_ctx = None
        try:
            _set_npu_device(self.device_id)
            magic, root_len = struct.unpack("!II", _recv_exact(conn, 8))
            if magic != _HANDSHAKE_MAGIC or root_len == 0 or root_len > 8192:
                raise ValueError(f"invalid HCCL KV handshake magic={magic:#x} len={root_len}")
            root_bytes = _recv_exact(conn, root_len)
            peer_ctx = self._lib.hccl_kv_peer_init(self._dev, 1, root_bytes)
            if not peer_ctx:
                conn.sendall(b"E")
                return
            conn.sendall(b"K")
            logger.info("[VLLM-HCCL-KV] Prefill accepted Decode reader %s", addr)
            while not self._closed:
                num_slabs, total_n = struct.unpack("!II", _recv_exact(conn, 8))
                if num_slabs == 0 or total_n == 0:
                    conn.sendall(b"0")
                    continue
                counts = struct.unpack(f"!{num_slabs}i", _recv_exact(conn, num_slabs * 4))
                vals = struct.unpack(f"!{2 * total_n}Q", _recv_exact(conn, total_n * 16))
                c_s = (ctypes.c_uint64 * total_n)(*vals[:total_n])
                c_l = (ctypes.c_uint64 * total_n)(*vals[total_n:])
                c_cnt = (ctypes.c_int32 * num_slabs)(*counts)
                copies = ctypes.c_int(0)
                with self._stage_lock:
                    rc = self._lib.hccl_kv_send_slabs(peer_ctx, c_s, c_l, c_cnt, num_slabs, ctypes.byref(copies))
                conn.sendall(b"0" if rc == 0 else b"1")
        except (ConnectionError, OSError):
            pass
        except Exception as exc:
            logger.exception("[VLLM-HCCL-KV] Prefill reader %s error: %s", addr, exc)
        finally:
            try:
                conn.close()
            except Exception:
                pass
            if peer_ctx:
                self._lib.hccl_kv_peer_destroy(peer_ctx)

    def _get_or_connect(self, session_id: str) -> tuple[socket.socket, Any]:
        with self._peers_lock:
            entry = self._peers.get(session_id)
            if entry is not None:
                return entry
        host, port = parse_session_host_port(session_id)
        _set_npu_device(self.device_id)
        buf = ctypes.create_string_buffer(8192)
        sz = ctypes.c_int(8192)
        rc = self._lib.hccl_kv_get_root_info(self.device_id, buf, ctypes.byref(sz))
        if rc != 0:
            raise RuntimeError(f"hccl_kv_get_root_info failed: {rc}")
        root_bytes = buf.raw[: sz.value]
        family = socket.AF_INET6 if ":" in host else socket.AF_INET
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        sock.connect((host, port))
        t0 = time.perf_counter()
        sock.sendall(struct.pack("!II", _HANDSHAKE_MAGIC, len(root_bytes)) + root_bytes)
        peer_ctx = self._lib.hccl_kv_peer_init(self._dev, 0, root_bytes)
        ack = _recv_exact(sock, 1)
        if not peer_ctx or ack != b"K":
            try:
                sock.close()
            except Exception:
                pass
            if peer_ctx:
                self._lib.hccl_kv_peer_destroy(peer_ctx)
            raise RuntimeError(f"HCCL KV handshake with {session_id} failed ack={ack!r}")
        logger.info(
            "[VLLM-HCCL-KV] Decode connected to Prefill %s in %.1f ms",
            session_id,
            (time.perf_counter() - t0) * 1000.0,
        )
        with self._peers_lock:
            self._peers[session_id] = (sock, peer_ctx)
        return sock, peer_ctx

    def batch_transfer_sync_read(
        self,
        session_id: str,
        local_dst_ptrs: Sequence[int],
        remote_src_ptrs: Sequence[int],
        lengths: Sequence[int],
    ) -> int:
        if len(local_dst_ptrs) == 0:
            return 0
        raw_n = len(local_dst_ptrs)
        all_s, all_d, all_l, slab_counts, merged_n = sort_coalesce_and_pack(
            local_dst_ptrs, remote_src_ptrs, lengths, self._slot_bytes
        )
        if not slab_counts:
            return 0
        num_slabs = len(slab_counts)
        total_n = len(all_s)
        try:
            with self._stage_lock:
                sock, peer_ctx = self._get_or_connect(session_id)
                hdr = struct.pack(
                    f"!II{num_slabs}i{2 * total_n}Q",
                    num_slabs,
                    total_n,
                    *slab_counts,
                    *all_s,
                    *all_l,
                )
                sock.sendall(hdr)
                c_d = (ctypes.c_uint64 * total_n)(*all_d)
                c_l = (ctypes.c_uint64 * total_n)(*all_l)
                c_cnt = (ctypes.c_int32 * num_slabs)(*slab_counts)
                recv_copies = ctypes.c_int(0)
                rc = self._lib.hccl_kv_recv_slabs(
                    peer_ctx, c_d, c_l, c_cnt, num_slabs, ctypes.byref(recv_copies)
                )
                ack = _recv_exact(sock, 1)
                if rc != 0 or ack != b"0":
                    raise RuntimeError(f"pipelined read failed rc={rc} ack={ack!r}")
            self._last_stats = (raw_n, merged_n, num_slabs, recv_copies.value)
            logger.debug(
                "[VLLM-HCCL-KV] read session=%s raw=%d merged=%d slabs=%d recv_copies=%d",
                session_id,
                raw_n,
                merged_n,
                num_slabs,
                recv_copies.value,
            )
        except Exception as exc:
            logger.error("[VLLM-HCCL-KV] Read from %s failed: %s", session_id, exc)
            with self._peers_lock:
                entry = self._peers.pop(session_id, None)
            if entry is not None:
                try:
                    entry[0].close()
                except Exception:
                    pass
                if entry[1]:
                    self._lib.hccl_kv_peer_destroy(entry[1])
            return -1
        return 0

    def batch_transfer_sync_read_arrays(
        self,
        session_id: str,
        local_dst_addrs: Any,
        remote_src_addrs: Any,
        lengths: Any,
    ) -> int:
        """NumPy uint64 array API exposed for vllm-ascend >= v0.34."""
        return self.batch_transfer_sync_read(
            session_id,
            local_dst_addrs.tolist() if hasattr(local_dst_addrs, "tolist") else local_dst_addrs,
            remote_src_addrs.tolist() if hasattr(remote_src_addrs, "tolist") else remote_src_addrs,
            lengths.tolist() if hasattr(lengths, "tolist") else lengths,
        )
