"""Centered 1x32 FP8 activation quantization with packed power-of-two scales.

 Triton JIT needs real GPU validation.
"""

import triton
import triton.language as tl


@triton.jit
def quantize_blocks(x, center, q, sf, rows, padded_rows: tl.constexpr,
                    width: tl.constexpr, BLOCK_ROWS: tl.constexpr):
    row = tl.program_id(0) * BLOCK_ROWS + tl.arange(0, BLOCK_ROWS)
    word = tl.program_id(1)
    col = word * 128 + tl.arange(0, 128)
    values = tl.load(x + row[:, None] * width + col[None, :],
                     mask=row[:, None] < rows, other=0).to(tl.float32)
    values -= tl.load(center + col).to(tl.float32)[None, :]
    groups = tl.reshape(values, (BLOCK_ROWS, 4, 32))
    amax = tl.maximum(tl.max(tl.abs(groups), axis=2), 1e-4)
    exponent = tl.ceil(tl.log2(amax / 448.0))
    scale = tl.exp2(exponent)
    quantized = tl.reshape(groups / scale[:, :, None], (BLOCK_ROWS, 128))
    quantized = tl.minimum(tl.maximum(quantized, -448.0), 448.0)
    tl.store(q + row[:, None] * width + col[None, :], quantized,
             mask=row[:, None] < rows)
    codes = (exponent.to(tl.int32) + 127).to(tl.uint32)
    packed = tl.sum(codes << (tl.arange(0, 4) * 8)[None, :], axis=1)
    tl.store(sf + word * padded_rows + row, packed, mask=row < rows)


def quantize(x, q, sf, center):
    rows, groups, dim = x.shape
    quantize_blocks[(triton.cdiv(rows, 16), groups * dim // 128)](
        x, center, q, sf, rows, sf.stride(1), groups * dim, 16, num_warps=4)
