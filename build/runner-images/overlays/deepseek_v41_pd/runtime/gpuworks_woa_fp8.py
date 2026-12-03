"""Centered SM90 FP8 prefill wo_a with BF16 fallback for rejected layers.

The checkpoint and original parameter tensors remain untouched. The common
component is multiplied using original BF16 operands with FP32 output.
 Triton Gluon compiles the vendor kernel.
"""

import logging
import os

import torch

from fp8_block32_gemm import alloc_counters, fp8_einsum_bhr_hdr_bhd
from gpuworks_woa_quant import quantize


enabled = os.environ.get('GPUWORKS_DSV41_WOA_FP8') == '1'
logger = logging.getLogger(__name__)


def prepare_weight(layer, groups, rank):
    weight = layer.weight.detach()
    n, k = weight.shape
    assert weight.dtype == torch.bfloat16 and n == groups * rank and k == 4096
    blocks = weight.float().reshape(n // 32, 32, k // 32, 32)
    amax = blocks.abs().amax(dim=(1, 3)).clamp_min_(1e-4)
    scales = torch.exp2(torch.ceil(torch.log2(amax / 448.0)))
    quantized = (blocks / scales[:, None, :, None]).to(torch.float8_e4m3fn)
    recovered = (quantized.float() * scales[:, None, :, None]).reshape(n, k).bfloat16()
    if not torch.equal(recovered, weight):
        raise RuntimeError('wo_a FP8 weight re-encoding is not lossless; refusing the candidate.')
    state = {'weight': quantized.reshape(groups, rank, k).contiguous(),
             'scales': scales.contiguous(), 'counters': alloc_counters(weight.device),
             'activation_checked': False, 'mode': None}
    layer._gpuworks_woa_fp8_state = state
    return state


def check_activation(x, out, weight):
    indices = torch.linspace(0, x.shape[0] - 1, min(32, x.shape[0]), device=x.device).long().unique()
    reference = torch.einsum('tgd,grd->tgr', x[indices], weight).float()
    a, b = out[indices].float().flatten(), reference.flatten()
    norm = torch.linalg.vector_norm(b)
    if norm == 0:
        cosine, relative_l2 = (1.0, 0.0) if torch.equal(a, b) else (0.0, float('inf'))
    else:
        cosine = float(torch.nn.functional.cosine_similarity(a, b, dim=0))
        relative_l2 = float(torch.linalg.vector_norm(a - b) / norm)
    return cosine, relative_l2


def apply_fp8_woa(x, layer, groups, rank, layer_id=None):
    assert x.is_contiguous() and x.dtype == torch.bfloat16
    assert tuple(x.shape[1:]) == (groups, 4096)
    state = getattr(layer, '_gpuworks_woa_fp8_state', None)
    if state is None:
        state = prepare_weight(layer, groups, rank)
    weight = layer.weight.view(groups, rank, 4096)
    if state['mode'] == 'bf16':
        return torch.einsum('tgd,grd->tgr', x, weight)
    rows = x.shape[0]
    center = x.mean(dim=0, dtype=torch.float32).bfloat16().contiguous()
    q = torch.empty_like(x, dtype=torch.float8_e4m3fn)
    scales = torch.empty((groups * 4096 // 128, (rows + 3) // 4 * 4),
                         device=x.device, dtype=torch.int32).t()[:rows]
    quantize(x, q, scales, center)
    out = torch.empty((rows, groups, rank), dtype=torch.bfloat16, device=x.device)
    fp8_einsum_bhr_hdr_bhd((q, scales), (state['weight'], state['scales']), out,
                         counters=state['counters'])
    common = torch.bmm(center.unsqueeze(1), weight.transpose(1, 2), out_dtype=torch.float32)
    out.add_(common.view(1, groups, rank))
    if not state['activation_checked']:
        cosine, relative_l2 = check_activation(x, out, weight)
        state['mode'] = 'fp8_centered' if cosine > .999 and relative_l2 < .05 else 'bf16'
        state['activation_checked'] = True
        logger.info('GPUWORKS_WOA_FP8 activation check: layer=%s rows=%d cosine=%.9f relative_l2=%.9f mode=%s; weight_reencoding=lossless',
                    layer_id, min(rows, 32), cosine, relative_l2, state['mode'])
        if state['mode'] == 'bf16':
            state.update(weight=None, scales=None, counters=None)
            return torch.einsum('tgd,grd->tgr', x, weight)
    return out
