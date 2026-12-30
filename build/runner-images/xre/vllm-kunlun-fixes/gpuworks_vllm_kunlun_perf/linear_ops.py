"""Linear, embedding/LM-head, and GDN projection runtime hooks for vLLM-Kunlun."""
# NOTE: Do NOT add `from __future__ import annotations` here: PyTorch's
# torch.library.infer_schema (used by vllm's direct_register_custom_op) rejects
# PEP 563 stringified type annotations such as 'torch.Tensor'.


def _ensure_kunlun_linear_op():
    import torch
    import kunlun_ops
    from vllm.utils.torch_utils import direct_register_custom_op

    vllm_ops = getattr(torch.ops, "vllm", None)
    if vllm_ops is not None and hasattr(vllm_ops, "gpuworks_kunlun_linear"):
        return vllm_ops.gpuworks_kunlun_linear
    if not callable(getattr(kunlun_ops, "matmul", None)):
        return None

    def _kunlun_linear(x: torch.Tensor, weight: torch.Tensor) -> torch.Tensor:
        flat = x if x.dim() == 2 else x.reshape(-1, x.shape[-1])
        if not flat.is_contiguous():
            flat = flat.contiguous()
        out = torch.empty((flat.shape[0], weight.shape[0]), dtype=x.dtype, device=x.device)
        kunlun_ops.matmul(flat, weight, out)
        if x.dim() == 2:
            return out
        return out.view(*x.shape[:-1], weight.shape[0])

    def _kunlun_linear_fake(x: torch.Tensor, weight: torch.Tensor) -> torch.Tensor:
        return x.new_empty((*x.shape[:-1], weight.shape[0]))

    direct_register_custom_op(
        op_name="gpuworks_kunlun_linear",
        op_func=_kunlun_linear,
        fake_impl=_kunlun_linear_fake,
    )
    return torch.ops.vllm.gpuworks_kunlun_linear


def patch_linear(mod) -> None:
    from . import flag, log, mark_patched, parse_int_env

    if not flag("KL_OPT_KL_LINEAR", "1") or not mark_patched("linear"):
        return

    import torch

    cls = getattr(mod, "UnquantizedLinearMethod", None)
    if cls is None:
        return
    kl_op = _ensure_kunlun_linear_op()
    if kl_op is None:
        return
    max_n = parse_int_env("KL_OPT_KL_LINEAR_MAX_N", 65536)
    orig_apply = cls.apply

    def _fast_apply(self, layer, x, bias=None):
        weight = getattr(layer, "weight", None)
        if (
            bias is None
            and weight is not None
            and x.is_cuda
            and weight.is_cuda
            and weight.is_contiguous()
            and x.dim() >= 2
            and 0 not in x.shape
            and x.dtype == weight.dtype
            and x.dtype in (torch.float16, torch.bfloat16)
            and weight.dim() == 2
            and weight.shape[0] <= max_n
            and x.shape[-1] == weight.shape[1]
        ):
            return kl_op(x, weight)
        return orig_apply(self, layer, x, bias)

    cls.apply = _fast_apply
    log(f"Enabled KL_OPT_KL_LINEAR (max_n={max_n})")


def patch_vocab_embedding(mod) -> None:
    from . import flag, log, mark_patched

    if not flag("KL_OPT_KL_LMHEAD", "1") or not mark_patched("vocab_embedding"):
        return

    import torch

    cls = getattr(mod, "UnquantizedEmbeddingMethod", None)
    if cls is None:
        return
    kl_op = _ensure_kunlun_linear_op()
    if kl_op is None:
        return
    orig_apply = cls.apply

    def _fast_emb_apply(self, layer, x, bias=None):
        weight = getattr(layer, "weight", None)
        if (
            bias is None
            and weight is not None
            and x.is_cuda
            and weight.is_cuda
            and weight.is_contiguous()
            and x.dim() >= 2
            and 0 not in x.shape
            and x.dtype == weight.dtype
            and x.dtype in (torch.float16, torch.bfloat16)
            and weight.dim() == 2
            and x.shape[-1] == weight.shape[1]
        ):
            return kl_op(x, weight)
        return orig_apply(self, layer, x, bias)

    cls.apply = _fast_emb_apply
    log("Enabled KL_OPT_KL_LMHEAD (UnquantizedEmbeddingMethod -> kunlun_ops.matmul)")


def patch_qwen3_5(mod) -> None:
    from . import flag, log, mark_patched

    # Disabled by default: merging qkvz+ba incurs extra contiguous copies at M > 1.
    if not flag("KL_OPT_MERGED_GDN_PROJ", "0") or not mark_patched("qwen3_5"):
        return

    import torch

    cls = getattr(mod, "Qwen3_5GatedDeltaNet", None)
    if cls is None:
        return
    kl_op = _ensure_kunlun_linear_op()
    if kl_op is None:
        return
    orig_fwd = cls.forward

    def _merged_forward(self, hidden_states: torch.Tensor, output: torch.Tensor):
        vllm_ops = getattr(torch.ops, "vllm", None)
        w_qkvz = getattr(self.in_proj_qkvz, "weight", None)
        w_ba = getattr(self.in_proj_ba, "weight", None)
        if (
            vllm_ops is None
            or not hasattr(vllm_ops, "gdn_attention_core")
            or w_qkvz is None
            or w_ba is None
            or getattr(self.in_proj_qkvz, "bias", None) is not None
            or getattr(self.in_proj_ba, "bias", None) is not None
            or not hidden_states.is_cuda
            or not w_qkvz.is_cuda
            or not w_ba.is_cuda
            or hidden_states.dim() != 2
            or hidden_states.shape[0] == 0
            or w_qkvz.dtype != w_ba.dtype
            or w_qkvz.dtype != hidden_states.dtype
            or w_qkvz.dtype not in (torch.float16, torch.bfloat16)
            or w_qkvz.dim() != 2
            or w_ba.dim() != 2
            or w_qkvz.shape[1] != w_ba.shape[1]
            or hidden_states.shape[1] != w_qkvz.shape[1]
            or w_ba.shape[0] % 2 != 0
        ):
            return orig_fwd(self, hidden_states, output)

        cache_key = (
            w_qkvz.data_ptr(),
            w_qkvz._version,
            w_qkvz.device,
            w_ba.data_ptr(),
            w_ba._version,
            w_ba.device,
        )
        merged_w = getattr(self, "_kl_merged_qkvzba_w", None)
        if merged_w is None or getattr(self, "_kl_merged_qkvzba_key", None) != cache_key:
            merged_w = torch.cat([w_qkvz.data, w_ba.data], dim=0).contiguous()
            self._kl_merged_qkvzba_w = merged_w
            self._kl_merged_qkvzba_key = cache_key
            self._kl_qkv_size = (self.key_dim * 2 + self.value_dim) // self.tp_size
            self._kl_z_size = self.value_dim // self.tp_size
            self._kl_ba_half = w_ba.shape[0] // 2

        num_tokens = hidden_states.size(0)
        qkvzba = kl_op(hidden_states, merged_w)
        mixed_qkv, z, b, a = qkvzba.split(
            [self._kl_qkv_size, self._kl_z_size, self._kl_ba_half, self._kl_ba_half],
            dim=-1,
        )
        z = z.reshape(num_tokens, -1, self.head_v_dim)
        if not mixed_qkv.is_contiguous():
            mixed_qkv = mixed_qkv.contiguous()
        if not b.is_contiguous():
            b = b.contiguous()
        if not a.is_contiguous():
            a = a.contiguous()

        core_attn_out = torch.zeros(
            (num_tokens, self.num_v_heads // self.tp_size, self.head_v_dim),
            dtype=hidden_states.dtype,
            device=hidden_states.device,
        )
        vllm_ops.gdn_attention_core(mixed_qkv, b, a, core_attn_out, self.prefix)

        z_shape_og = z.shape
        core_attn_out = core_attn_out.reshape(-1, core_attn_out.shape[-1])
        z = z.reshape(-1, z.shape[-1])
        core_attn_out = self.norm(core_attn_out, z)
        core_attn_out = core_attn_out.reshape(z_shape_og).flatten(-2)
        output[:num_tokens], _ = self.out_proj(core_attn_out)

    cls.forward = _merged_forward
    log("Enabled KL_OPT_MERGED_GDN_PROJ (Qwen3_5GatedDeltaNet single-GEMM qkvz+ba)")
