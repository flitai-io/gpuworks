"""One dedicated HIP allocation per rank. Do not expose the PyTorch allocator arena."""

import ctypes as C
import socket

import torch
import torch.distributed as dist
from sglang.srt.distributed.parallel_state import get_tp_group
from sglang.srt.distributed.device_communicators.cuda_wrapper import (
    get_loaded_hip_runtime,
)


class IpcHandle(C.Structure):
    _fields_ = [("payload", C.c_char * 64)]


def checked(rc, call):
    if rc:
        raise RuntimeError(f"HIP {call} failed with code {rc}")


class LayerPeers:
    def __init__(self, pool):
        group = get_tp_group()
        host = group.cpu_group
        n = dist.get_world_size(host)
        rank = dist.get_rank(host)
        if (
            n != 8
            or pool.layer_shard_enabled
            or pool.start_layer != 0
            or pool.layer_num != 106
        ):
            raise RuntimeError(
                "GLM BW layer sharing requires single-node TP8, PP1, 106 logical layers"
            )
        if (pool.kv_cache_dim, pool.store_dtype) != (576, torch.bfloat16):
            raise ValueError("Unexpected HCU latent cache row")
        self.n, self.rank, self.group = n, rank, group
        device = torch.device("cuda", torch.cuda.current_device())
        self.sync = torch.zeros(1024, device=device, dtype=torch.bfloat16)
        # Allocate independently of the PyTorch expandable-segments allocator.
        per = (pool.layer_num + n - 1) // n
        rows = pool.size + pool.page_size
        nb = per * rows * pool.kv_cache_dim * pool.store_dtype.itemsize
        # The process owns this arena until worker exit. Peer views must remain
        # valid across graph replays and asynchronous host-cache transfers.
        lib = get_loaded_hip_runtime()
        ptr = C.c_void_p()
        checked(lib.hipMalloc(C.byref(ptr), C.c_size_t(nb)), "malloc")
        checked(lib.hipMemset(ptr, 0, C.c_size_t(nb)), "memset")
        handle = IpcHandle()
        checked(lib.hipIpcGetMemHandle(C.byref(handle), ptr), "get handle")
        handles = [None] * n
        dist.all_gather_object(
            handles, (socket.gethostname(), nb, bytes(handle)), group=host
        )
        if any(h[0] != socket.gethostname() or h[1] != nb for h in handles):
            raise ValueError(
                "All TP ranks must be on this host with equal cache capacity"
            )
        self.blocks = []
        for i, (_, _, data) in enumerate(handles):
            if rank == i:
                addr = ptr
            else:
                addr = C.c_void_p()
                h = IpcHandle.from_buffer_copy(data)
                checked(
                    lib.hipIpcOpenMemHandle(C.byref(addr), h, C.c_uint(1)),
                    "open handle",
                )
            storage = torch._C._construct_storage_from_data_pointer(
                addr.value, device, nb
            )
            view = torch.empty(0, dtype=pool.store_dtype, device=device).set_(
                storage, 0, (per, rows, 1, pool.kv_cache_dim)
            )
            self.blocks.append(view)
        # An HCU worker owns its allocation and imported mappings until worker exit.
        # Before installing any view, test all eight peer links with actual GPU reads.
        self.blocks[rank][0, 0].view(torch.uint8).fill_(rank + 3)
        torch.cuda.synchronize()
        dist.barrier(group=host)
        observed = [
            int((block[0, 0].view(torch.uint8).int() + 1).amin().item())
            for block in self.blocks
        ]
        dist.barrier(group=host)
        self.blocks[rank][0, 0].zero_()
        torch.cuda.synchronize()
        dist.barrier(group=host)
        if observed != list(range(4, n + 4)):
            raise RuntimeError(f"KV peer check failed {observed!r}")
        self.buffers = [self.blocks[i % n][i // n] for i in range(pool.layer_num)]
        print(
            f"GLM HSW KV peer validation passed rank={rank}, n={n}, bytes={nb}, slots={pool.size}",
            flush=True,
        )

    def owns(self, i):
        return i % self.n == self.rank

    def publish(self):
        # The stream dependency is required even on ranks with no writes.
        # Graph capture replays the same cross-rank ordering.
        self.group.all_reduce(self.sync)
