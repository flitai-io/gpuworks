"""FP8 group-32 quantization with TMA-aligned, column-major FP32 scales."""

import torch
import triton
import triton.language as tl


# @@ Triton specializes both kernels for the selected activation layout.
@triton.jit
def _scales(peak):
    # The input is BF16 and the largest finite E4M3 value is 448 = 1.75 * 256.
    # Round peak / 448 up to a power of two without log2 boundary errors.
    bits = tl.maximum(peak, 1.0e-10).to(tl.int32, bitcast=True)
    exponent = (bits >> 23) - 8 + ((bits & 0x7fffff) > 0x600000).to(tl.int32)
    scale = (exponent << 23).to(tl.float32, bitcast=True)
    inverse = ((254 - exponent) << 23).to(tl.float32, bitcast=True)
    return scale, inverse


@triton.jit
def _fp8_columns_kernel(X, Q, S, ROWS: tl.constexpr, GROUPS: tl.constexpr, PAD: tl.constexpr):
    # Decode uses narrow batches. Each program handles 16 consecutive groups.
    offsets = tl.program_id(0) * 16 + tl.arange(0, 16)
    ids = offsets[:, None] * 32 + tl.arange(0, 32)[None, :]
    live = offsets < ROWS * GROUPS
    values = tl.load(X + ids, mask=live[:, None], other=0).to(tl.float32)
    scale, inverse = _scales(tl.max(tl.abs(values), axis=1))
    converted = (values * inverse[:, None]).to(Q.dtype.element_ty)
    tl.store(Q + ids, converted, mask=live[:, None])
    tl.store(S + (offsets % GROUPS) * PAD + offsets // GROUPS, scale, mask=live)


@triton.jit
def _prefill_columns_kernel(X, Q, S, ROWS: tl.constexpr, GROUPS: tl.constexpr):
    # On long prefills a 16-row x 8-group tile coalesces stores across rows.
    rows = tl.program_id(0) * 16 + tl.arange(0, 16)
    groups = tl.program_id(1) * 8 + tl.arange(0, 8)
    offsets = rows[:, None] * GROUPS + groups[None, :]
    ids = offsets[:, :, None] * 32 + tl.arange(0, 32)[None, None, :]
    live = (rows[:, None] < ROWS) & (groups[None, :] < GROUPS)
    values = tl.load(X + ids, mask=live[:, :, None], other=0).to(tl.float32)
    scale, inverse = _scales(tl.max(tl.abs(values), axis=2))
    converted = (values * inverse[:, :, None]).to(Q.dtype.element_ty)
    tl.store(Q + ids, converted, mask=live[:, :, None])
    tl.store(S + groups[:, None] * ROWS + rows[None, :], tl.trans(scale), mask=tl.trans(live))


def fp8_columns(x):
    rows, k = x.shape
    groups = k // 32
    pad = triton.cdiv(rows, 4) * 4
    q = torch.empty_like(x, dtype=torch.float8_e4m3fn)
    s = torch.empty((groups, pad), device=x.device, dtype=torch.float32)
    if rows in (8192, 32768):
        grid = (triton.cdiv(rows, 16), triton.cdiv(groups, 8))
        _prefill_columns_kernel[grid](x, q, s, rows, groups, num_warps=4, num_stages=1)
    else:
        grid = (triton.cdiv(rows * groups, 16),)
        _fp8_columns_kernel[grid](x, q, s, rows, groups, pad, num_warps=4, num_stages=1)
    return q, s[:, :rows].T
