"""P-only CP4 routing; original gate weights and FP32 logits are preserved.

The eager-only scope temporarily binds
one gate instance's forward method and restores it even when forwarding fails.
"""

from contextlib import contextmanager
import json
import logging

import torch
import torch.distributed as dist


logger = logging.getLogger(__name__)


@contextmanager
def cp_router_scope(gate, parallel, layer_id, *, enabled):
    if not enabled:
        yield
        return
    original = gate.forward

    def forward(hidden, *args, **kwargs):
        eligible = (
            parallel.tp_size == parallel.attn_cp_size == 4
            and parallel.attn_tp_size == parallel.attn_dp_size == 1
            and hidden.shape == (140000, 5120)
            and gate.weight.shape == (384, 5120)
            and hidden.dtype == gate.weight.dtype == torch.bfloat16
            and getattr(gate, '_gpuworks_cp_router_validated', None) is not False
        )
        if not eligible:
            return original(hidden, *args, **kwargs)
        # Rank equality is an assertion inside the common branch, never a
        # rank-dependent collective-selection predicate.
        assert parallel.tp_rank == parallel.attn_cp_rank
        local = hidden.chunk(4, dim=0)[parallel.attn_cp_rank].contiguous()
        partial = original(local, *args, **kwargs)
        assert partial.dtype == torch.float32 and partial.shape == (35000, 384)
        logits = parallel.tp_group.all_gather(partial, dim=0)
        if getattr(gate, '_gpuworks_cp_router_validated', None) is None:
            reference = original(hidden, *args, **kwargs)
            differences = (logits != reference).sum(dtype=torch.int32).reshape(1)
            dist.all_reduce(differences, group=parallel.tp_group.device_group)
            count = differences.item()
            gate._gpuworks_cp_router_validated = count == 0
            logger.info('GPUWORKS_CP_ROUTER_CHECK %s', json.dumps({
                'layer': layer_id, 'cp_rank': parallel.attn_cp_rank,
                'tp_rank': parallel.tp_rank, 'global_rows': hidden.shape[0],
                'local_rows': local.shape[0], 'dtype': str(logits.dtype),
                'bitwise_equal': count == 0, 'global_different_elements': count,
                'mode': 'cp4' if count == 0 else 'native_fallback',
            }, sort_keys=True))
            if count:
                return reference
        return logits

    gate.forward = forward
    try:
        yield
    finally:
        gate.forward = original
