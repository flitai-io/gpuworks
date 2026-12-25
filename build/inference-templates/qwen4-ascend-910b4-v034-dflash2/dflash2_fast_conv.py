"""Fused Ascend NPU Triton kernel for DFlash2 grouped causal conv (taps=2)."""
import torch
from vllm.triton_utils import tl, triton


@triton.jit
def _fast_grouped_conv_taps2_kernel(
    x_ptr,
    delta_ptr,
    base_ptr,
    out_ptr,
    x_stride_row,
    delta_stride_row,
    delta_stride_tap,
    base_stride_tap,
    out_stride_row,
    BLOCK_SIZE: tl.constexpr,
    NUM_GROUPS: tl.constexpr,
    GROUP_SIZE: tl.constexpr,
):
    row = tl.program_id(0)
    pos = row % BLOCK_SIZE
    g_offs = tl.arange(0, NUM_GROUPS)
    c_offs = tl.arange(0, NUM_GROUPS * GROUP_SIZE)
    d0 = tl.load(delta_ptr + row * delta_stride_row + g_offs).to(tl.float32)
    b0 = tl.load(base_ptr + c_offs).to(tl.float32)
    x0 = tl.load(x_ptr + row * x_stride_row + c_offs).to(tl.float32)
    c0 = b0 + tl.reshape(tl.broadcast_to(d0[:, None], (NUM_GROUPS, GROUP_SIZE)), (NUM_GROUPS * GROUP_SIZE,))
    acc = c0 * x0
    if pos > 0:
        d1 = tl.load(delta_ptr + row * delta_stride_row + delta_stride_tap + g_offs).to(tl.float32)
        b1 = tl.load(base_ptr + base_stride_tap + c_offs).to(tl.float32)
        x1 = tl.load(x_ptr + (row - 1) * x_stride_row + c_offs).to(tl.float32)
        c1 = b1 + tl.reshape(tl.broadcast_to(d1[:, None], (NUM_GROUPS, GROUP_SIZE)), (NUM_GROUPS * GROUP_SIZE,))
        acc = acc + c1 * x1
    tl.store(out_ptr + row * out_stride_row + c_offs, acc.to(x_ptr.dtype.element_ty))


@torch.library.custom_op("vllm_ascend::dflash2_fast_grouped_conv", mutates_args=())
def dflash2_fast_grouped_conv(
    hidden_states: torch.Tensor,
    delta: torch.Tensor,
    base: torch.Tensor,
    block_size: int,
    num_groups: int,
    group_size: int,
) -> torch.Tensor:
    out = torch.empty_like(hidden_states)
    if hidden_states.shape[0] == 0:
        return out
    x = hidden_states.contiguous()
    d = delta.contiguous()
    b = base.contiguous()
    _fast_grouped_conv_taps2_kernel[(x.shape[0],)](
        x,
        d,
        b,
        out,
        x.stride(0),
        d.stride(0),
        d.stride(1),
        b.stride(0),
        out.stride(0),
        BLOCK_SIZE=block_size,
        NUM_GROUPS=num_groups,
        GROUP_SIZE=group_size,
    )
    return out


@dflash2_fast_grouped_conv.register_fake
def _(
    hidden_states: torch.Tensor,
    delta: torch.Tensor,
    base: torch.Tensor,
    block_size: int,
    num_groups: int,
    group_size: int,
) -> torch.Tensor:
    return torch.empty_like(hidden_states)
