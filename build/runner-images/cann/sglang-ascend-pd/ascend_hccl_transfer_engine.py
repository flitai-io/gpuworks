"""Dynamic nP x mD native CANN libhccl.so RoCE TransferEngine for SGLang-Ascend PD.

Opt-in via SGLANG_ASCEND_PD_HCCL=1 (pdmode sglang-ascend-hccl).

Each Decode rank binds an ephemeral TCP control listener and advertises
``<hostname>:<port>`` as its SGLang ``session_id``. When a Prefill rank first
transfers KV blocks to a Decode ``session_id``, it performs a lightweight
two-party ``HcclGetRootInfo`` / ``HcclCommInitRootInfo`` rendezvous over that
TCP socket and caches the resulting 2-rank HCCL RoCE communicator. All
subsequent transfers coalesce scattered HBM/host blocks into 64 MiB slabs via
``aclrtMemcpyAsync`` + ``HcclSend`` / ``HcclRecv``.
"""

from __future__ import annotations

import ctypes
import logging
import os
import socket
import struct
import threading
import time
from typing import Any, Dict, List, Optional, Tuple

logger = logging.getLogger(__name__)

HANDSHAKE_MAGIC = 0x48434B56  # "HCKV"
DEFAULT_LIB_PATH = "/opt/gpuworks/sglang-ascend-pd/libhccl_kv_te.so"


def _stage_bytes() -> int:
    raw = os.environ.get("SGLANG_ASCEND_PD_STAGE_MB", "64").strip()
    try:
        mb = max(1, int(raw))
    except ValueError:
        mb = 64
    return mb * 1024 * 1024


def recv_exact(sock: socket.socket, n: int) -> bytes:
    buf = bytearray()
    while len(buf) < n:
        chunk = sock.recv(n - len(buf))
        if not chunk:
            raise ConnectionError("peer closed HCCL KV control socket")
        buf.extend(chunk)
    return bytes(buf)


def parse_session_host_port(session_id: str) -> Tuple[str, int]:
    """Parse ``host:port``, ``[ipv6]:port``, and optional ``_suffix`` tags."""
    raw = session_id.strip()
    if not raw:
        raise ValueError("empty session_id")
    if raw.startswith("["):
        end = raw.index("]")
        host = raw[1:end]
        rest = raw[end + 1 :]
        if not rest.startswith(":"):
            raise ValueError(f"missing port in session_id: {session_id!r}")
        port_str = rest[1:].split("_", 1)[0]
    else:
        host, port_part = raw.rsplit(":", 1)
        port_str = port_part.split("_", 1)[0]
    port = int(port_str)
    if not host or port <= 0 or port > 65535:
        raise ValueError(f"invalid session_id: {session_id!r}")
    return host, port


def format_session_id(hostname: str, port: int) -> str:
    if ":" in hostname and not hostname.startswith("["):
        return f"[{hostname}]:{port}"
    return f"{hostname}:{port}"


def pack_slabs(
    buffers: List[int],
    peer_buffer_addresses: List[int],
    lengths: List[int],
    max_slab_bytes: int,
) -> List[Tuple[List[int], List[int], List[int]]]:
    """Pack arbitrary scattered blocks into ``<= max_slab_bytes`` contiguous slabs."""
    if not (len(buffers) == len(peer_buffer_addresses) == len(lengths)):
        raise ValueError("buffers, peer_buffer_addresses, and lengths must have equal length")
    if max_slab_bytes <= 0:
        raise ValueError("max_slab_bytes must be positive")
    slabs: List[Tuple[List[int], List[int], List[int]]] = []
    cur_s: List[int] = []
    cur_d: List[int] = []
    cur_l: List[int] = []
    cur_bytes = 0
    for s_ptr, d_ptr, length in zip(buffers, peer_buffer_addresses, lengths):
        rem = int(length)
        if rem < 0:
            raise ValueError(f"negative transfer length: {rem}")
        off = 0
        while rem > 0:
            chunk = min(rem, max_slab_bytes)
            if cur_bytes + chunk > max_slab_bytes and cur_s:
                slabs.append((cur_s, cur_d, cur_l))
                cur_s, cur_d, cur_l, cur_bytes = [], [], [], 0
            cur_s.append(int(s_ptr) + off)
            cur_d.append(int(d_ptr) + off)
            cur_l.append(chunk)
            cur_bytes += chunk
            off += chunk
            rem -= chunk
    if cur_s:
        slabs.append((cur_s, cur_d, cur_l))
    return slabs


def _set_npu_device(npu_id: int) -> None:
    try:
        import torch  # type: ignore

        if hasattr(torch, "npu"):
            torch.npu.set_device(npu_id)
    except Exception:
        pass


def _load_native_lib(lib_path: Optional[str] = None) -> Any:
    path = lib_path or os.environ.get("SGLANG_ASCEND_PD_LIB", DEFAULT_LIB_PATH)
    lib = ctypes.CDLL(path)
    lib.hccl_kv_device_init.argtypes = [ctypes.c_int, ctypes.c_size_t]
    lib.hccl_kv_device_init.restype = ctypes.c_void_p
    lib.hccl_kv_device_destroy.argtypes = [ctypes.c_void_p]
    lib.hccl_kv_get_root_info.argtypes = [
        ctypes.c_int,
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_int),
    ]
    lib.hccl_kv_get_root_info.restype = ctypes.c_int
    lib.hccl_kv_peer_init.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_void_p]
    lib.hccl_kv_peer_init.restype = ctypes.c_void_p
    lib.hccl_kv_peer_destroy.argtypes = [ctypes.c_void_p]
    lib.hccl_kv_send_batch.argtypes = [
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.c_int,
    ]
    lib.hccl_kv_send_batch.restype = ctypes.c_int
    lib.hccl_kv_recv_batch.argtypes = [
        ctypes.c_void_p,
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.POINTER(ctypes.c_uint64),
        ctypes.c_int,
    ]
    lib.hccl_kv_recv_batch.restype = ctypes.c_int
    return lib


class AscendHcclTransferEngine:
    """Drop-in CANN ``libhccl.so`` RoCE TransferEngine for SGLang-Ascend PD."""

    def __init__(
        self,
        hostname: str,
        npu_id: int,
        disaggregation_mode: Any,
        *,
        native_lib: Any = None,
        stage_bytes: Optional[int] = None,
    ):
        self.hostname = hostname
        self.npu_id = int(npu_id)
        self.disaggregation_mode = disaggregation_mode
        mode_name = getattr(disaggregation_mode, "value", str(disaggregation_mode)).lower()
        if "prefill" in mode_name:
            self.role = "Prefill"
        elif "decode" in mode_name:
            self.role = "Decode"
        else:
            raise ValueError(f"Unsupported DisaggregationMode: {disaggregation_mode!r}")

        self.stage_bytes = int(stage_bytes) if stage_bytes is not None else _stage_bytes()
        self.lib = native_lib if native_lib is not None else _load_native_lib()

        _set_npu_device(self.npu_id)
        self._dev = self.lib.hccl_kv_device_init(self.npu_id, self.stage_bytes)
        if not self._dev:
            raise RuntimeError(f"hccl_kv_device_init(npu={self.npu_id}) failed")

        self._stage_lock = threading.Lock()
        self._peers_lock = threading.Lock()
        self._peers: Dict[str, Tuple[socket.socket, Any]] = {}
        self._closed = threading.Event()
        self._srv: Optional[socket.socket] = None

        if self.role == "Decode":
            family = socket.AF_INET6 if ":" in self.hostname else socket.AF_INET
            bind_host = "::" if family == socket.AF_INET6 else "0.0.0.0"
            self._srv = socket.socket(family, socket.SOCK_STREAM)
            self._srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            self._srv.bind((bind_host, 0))
            self._srv.listen(32)
            self.rpc_port = self._srv.getsockname()[1]
            self.session_id = format_session_id(self.hostname, self.rpc_port)
            t = threading.Thread(
                target=self._accept_loop,
                daemon=True,
                name=f"hccl-kv-accept-{self.npu_id}",
            )
            t.start()
            logger.info("[HCCL_KV] Decode listening at session=%s npu=%d", self.session_id, self.npu_id)
        else:
            self.rpc_port = 0
            self.session_id = format_session_id(self.hostname, 0)
            logger.info("[HCCL_KV] Prefill ready (dynamic HCCL RoCE peer handshake) npu=%d", self.npu_id)

    def _accept_loop(self) -> None:
        assert self._srv is not None
        while not self._closed.is_set():
            try:
                conn, addr = self._srv.accept()
            except OSError:
                break
            conn.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            t = threading.Thread(target=self._serve_peer, args=(conn, addr), daemon=True)
            t.start()

    def _serve_peer(self, conn: socket.socket, addr: Any) -> None:
        peer_ctx = None
        try:
            _set_npu_device(self.npu_id)
            magic, root_len = struct.unpack("!II", recv_exact(conn, 8))
            if magic != HANDSHAKE_MAGIC or root_len == 0 or root_len > 8192:
                raise ValueError(f"bad HCCL KV handshake magic={magic:#x} len={root_len}")
            root_bytes = recv_exact(conn, root_len)
            peer_ctx = self.lib.hccl_kv_peer_init(self._dev, 1, root_bytes)
            if not peer_ctx:
                conn.sendall(b"E")
                return
            conn.sendall(b"K")
            while not self._closed.is_set():
                n = struct.unpack("!I", recv_exact(conn, 4))[0]
                if n == 0:
                    conn.sendall(b"0")
                    continue
                vals = struct.unpack(f"!{2 * n}Q", recv_exact(conn, n * 16))
                ptrs = (ctypes.c_uint64 * n)(*vals[:n])
                lens = (ctypes.c_uint64 * n)(*vals[n:])
                with self._stage_lock:
                    rc = self.lib.hccl_kv_recv_batch(peer_ctx, ptrs, lens, n)
                conn.sendall(b"0" if rc == 0 else b"1")
        except ConnectionError:
            pass
        except Exception as e:
            logger.exception("[HCCL_KV] Decode peer %s error: %s", addr, e)
        finally:
            try:
                conn.close()
            except OSError:
                pass
            if peer_ctx:
                self.lib.hccl_kv_peer_destroy(peer_ctx)

    def _get_or_connect_peer(self, session_id: str) -> Tuple[socket.socket, Any]:
        with self._peers_lock:
            entry = self._peers.get(session_id)
            if entry is not None:
                return entry
        host, port = parse_session_host_port(session_id)
        _set_npu_device(self.npu_id)
        buf = ctypes.create_string_buffer(8192)
        sz = ctypes.c_int(8192)
        rc = self.lib.hccl_kv_get_root_info(self.npu_id, buf, ctypes.byref(sz))
        if rc != 0:
            raise RuntimeError(f"hccl_kv_get_root_info failed: {rc}")
        root_bytes = buf.raw[: sz.value]

        family = socket.AF_INET6 if ":" in host else socket.AF_INET
        sock = socket.socket(family, socket.SOCK_STREAM)
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
        for attempt in range(60):
            try:
                sock.connect((host, port))
                break
            except OSError:
                if attempt == 59:
                    sock.close()
                    raise
                time.sleep(0.25)

        t0 = time.perf_counter()
        sock.sendall(struct.pack("!II", HANDSHAKE_MAGIC, len(root_bytes)) + root_bytes)
        peer_ctx = self.lib.hccl_kv_peer_init(self._dev, 0, root_bytes)
        ack = recv_exact(sock, 1)
        if not peer_ctx or ack != b"K":
            sock.close()
            if peer_ctx:
                self.lib.hccl_kv_peer_destroy(peer_ctx)
            raise RuntimeError(f"HCCL KV handshake with {session_id} failed (ack={ack!r})")
        logger.info(
            "[HCCL_KV] Connected dynamic HCCL RoCE peer %s in %.1fms",
            session_id,
            (time.perf_counter() - t0) * 1000.0,
        )
        with self._peers_lock:
            self._peers[session_id] = (sock, peer_ctx)
        return sock, peer_ctx

    def _drop_peer(self, session_id: str) -> None:
        with self._peers_lock:
            entry = self._peers.pop(session_id, None)
        if entry is not None:
            sock, peer_ctx = entry
            try:
                sock.close()
            except OSError:
                pass
            if peer_ctx:
                self.lib.hccl_kv_peer_destroy(peer_ctx)

    def close(self) -> None:
        self._closed.set()
        if self._srv is not None:
            try:
                self._srv.close()
            except OSError:
                pass
            self._srv = None
        with self._peers_lock:
            sessions = list(self._peers.keys())
        for sid in sessions:
            self._drop_peer(sid)
        if self._dev:
            self.lib.hccl_kv_device_destroy(self._dev)
            self._dev = None

    def get_session_id(self) -> str:
        return self.session_id

    def initialize(self) -> None:
        pass

    def register(self, ptr: int, length: int) -> int:
        return 0

    def batch_register(self, ptrs: List[int], lengths: List[int]) -> int:
        return 0

    def transfer_sync(self, session_id: str, buffer: int, peer_buffer_address: int, length: int) -> int:
        return self.batch_transfer_sync(session_id, [buffer], [peer_buffer_address], [length])

    def batch_transfer_sync(
        self,
        session_id: str,
        buffers: List[int],
        peer_buffer_addresses: List[int],
        lengths: List[int],
    ) -> int:
        if not buffers:
            return 0
        slabs = pack_slabs(buffers, peer_buffer_addresses, lengths, self.stage_bytes)
        t0 = time.perf_counter()
        tot_bytes = sum(int(x) for x in lengths)
        try:
            with self._stage_lock:
                sock, peer_ctx = self._get_or_connect_peer(session_id)
                for s_list, d_list, l_list in slabs:
                    n = len(s_list)
                    sock.sendall(struct.pack(f"!I{2 * n}Q", n, *d_list, *l_list))
                    c_s = (ctypes.c_uint64 * n)(*s_list)
                    c_l = (ctypes.c_uint64 * n)(*l_list)
                    rc = self.lib.hccl_kv_send_batch(peer_ctx, c_s, c_l, n)
                    ack = recv_exact(sock, 1)
                    if rc != 0 or ack != b"0":
                        raise RuntimeError(f"slab transfer failed rc={rc} ack={ack!r}")
        except Exception as e:
            logger.error("[HCCL_KV] Transfer to %s failed: %s", session_id, e)
            self._drop_peer(session_id)
            return -1
        dt_ms = (time.perf_counter() - t0) * 1000.0
        if tot_bytes >= 1024 * 1024 and dt_ms > 0:
            logger.info(
                "[HCCL_KV] XFER %.1f MiB (%d blks, %d slabs) in %.1fms (%.2f GB/s)",
                tot_bytes / 1048576.0,
                len(buffers),
                len(slabs),
                dt_ms,
                tot_bytes / (dt_ms / 1000.0) / 1e9,
            )
        return 0

    batch_transfer_sync_write = batch_transfer_sync
