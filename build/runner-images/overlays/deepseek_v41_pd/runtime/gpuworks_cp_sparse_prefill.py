"""Calibrate Q8 and BF16 sparse attention against native paged CP4 outputs."""

import logging
import math

import torch
import torch.distributed as dist


logger = logging.getLogger(__name__)


def eligible(backend, batch, num_queries, parallel, cp_active):
    metadata = backend.forward_metadata
    return (
        cp_active
        and batch.forward_mode.is_extend_without_speculative()
        and num_queries == 35000
        and parallel.tp_size == 4
        and parallel.attn_cp_size == 4
        and parallel.attn_tp_size == 1
        and parallel.attn_dp_size == 1
        and batch.extend_seq_lens_cpu is not None
        and list(batch.extend_seq_lens_cpu) == [140000]
        and batch.seq_lens_cpu is not None
        and batch.seq_lens_cpu.tolist() == [140000]
        and metadata is not None
        and metadata.late_layer_tail is None
        and backend.token_to_kv_pool.request_window is None
    )


def compare_outputs(candidate, reference):
    """Compare every output element, with bounded FP32 temporary storage."""
    assert candidate.shape == reference.shape
    assert candidate.dtype == reference.dtype
    sums = torch.zeros(4, dtype=torch.float64, device=candidate.device)
    maximum = torch.zeros((), dtype=torch.float32, device=candidate.device)
    for actual, expected in zip(candidate.split(1024), reference.split(1024), strict=True):
        x, y = actual.float(), expected.float()
        difference = x - y
        sums.add_(torch.stack((x.square().sum(), y.square().sum(),
                               (x * y).sum(), difference.square().sum())).double())
        maximum = torch.maximum(maximum, difference.abs().max())
    x2, y2, xy, d2, max_abs = torch.cat((sums, maximum.double().reshape(1))).tolist()
    finite = all(math.isfinite(value) for value in (x2, y2, xy, d2, max_abs))
    cosine = xy / math.sqrt(max(x2 * y2, 1e-300)) if finite else None
    relative_l2 = math.sqrt(d2 / max(y2, 1e-300)) if finite else None
    passed = finite and cosine > .999 and relative_l2 < .05
    return dict(finite=finite, cosine=cosine, relative_l2=relative_l2,
                max_abs=max_abs if finite else None,
                compared_elements=candidate.numel(), local_pass=passed)


def forward_attention(backend, q, k, v, layer, forward_batch, compress_ratio,
                      save_kv_cache=True, attn_sink=None, query_layout=None,
                      *, parallel, cp_active, **kwargs):
    native = backend._gpuworks_native_forward_attention
    arguments = dict(q=q, k=k, v=v, layer=layer, forward_batch=forward_batch,
                     compress_ratio=compress_ratio, save_kv_cache=save_kv_cache,
                     attn_sink=attn_sink, query_layout=query_layout, **kwargs)
    if not eligible(backend, forward_batch, q.shape[0], parallel, cp_active):
        return native(**arguments)
    assert parallel.tp_rank == parallel.attn_cp_rank
    assert tuple(q.shape[-2:]) == (64, 512), q.shape
    decisions = getattr(backend, '_gpuworks_cp_sparse_decisions', None)
    if decisions is None:
        decisions = backend._gpuworks_cp_sparse_decisions = {}

    def run(mode, *, store):
        previous_mode = getattr(backend, '_gpuworks_cp_sparse_selected', 'q8')
        previous_paged = getattr(backend, '_gpuworks_cp_sparse_force_paged', False)
        backend._gpuworks_cp_sparse_selected = mode
        backend._gpuworks_cp_sparse_force_paged = mode == 'paged'
        try:
            return native(**{**arguments, 'save_kv_cache': store})
        finally:
            backend._gpuworks_cp_sparse_selected = previous_mode
            backend._gpuworks_cp_sparse_force_paged = previous_paged

    layer_id = layer.layer_id
    if layer_id in decisions:
        return run(decisions[layer_id], store=save_kv_cache)

    q8 = run('q8', store=save_kv_cache)
    reference = run('paged', store=False)
    q8_metrics = compare_outputs(q8, reference)
    bf16 = run('bf16', store=False)
    bf16_metrics = compare_outputs(bf16, reference)
    reference_finite = torch.stack([
        torch.isfinite(chunk).all() for chunk in reference.split(1024)]).all()
    flags = torch.stack((torch.tensor(int(q8_metrics['local_pass']), device=q.device),
                         torch.tensor(int(bf16_metrics['local_pass']), device=q.device),
                         reference_finite.int())).int()
    dist.all_reduce(flags, op=dist.ReduceOp.MIN, group=parallel.tp_group.device_group)
    q8_pass, bf16_pass, native_finite = (bool(value) for value in flags.tolist())
    assert native_finite, 'Reject nonfinite native reference on all ranks'
    selected = 'q8' if q8_pass else 'bf16' if bf16_pass else 'paged'
    decisions[layer_id] = selected
    logger.info('CP sparse prefill selected %s for layer %s', selected, layer_id)
    return {'q8': q8, 'bf16': bf16, 'paged': reference}[selected]
