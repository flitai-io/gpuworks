"""Attention, GDN, RMSNorm, and sampling runtime hooks for vLLM-Kunlun."""
# NOTE: Do NOT add `from __future__ import annotations` here: PyTorch's
# torch.library.infer_schema (used by vllm's direct_register_custom_op) rejects
# PEP 563 stringified type annotations such as 'torch.Tensor'.


def _ensure_safe_snr_op(max_chunk: int):
    import torch
    import xspeedgate_ops  # noqa: F401
    from vllm.utils.torch_utils import direct_register_custom_op

    vllm_ops = getattr(torch.ops, "vllm", None)
    if vllm_ops is not None and hasattr(vllm_ops, "gpuworks_safe_snr"):
        return vllm_ops.gpuworks_safe_snr

    def _safe_snr(
        qkv: torch.Tensor,
        q_weights: torch.Tensor,
        k_weights: torch.Tensor,
        pos1d: torch.Tensor,
        cos_sin_cache: torch.Tensor,
        q_size: int,
        kv_size: int,
        num_q_heads: int,
        num_kv_heads: int,
        head_dim: int,
        rotary_dim: int,
        attn_output_gate: bool,
    ) -> tuple[torch.Tensor, torch.Tensor, torch.Tensor, torch.Tensor]:
        n = qkv.shape[0]
        if n <= max_chunk:
            q, k, v, gate = torch.ops.xspeedgate_ops.split_norm_rope_neox(
                qkv=qkv,
                q_weights=q_weights,
                k_weights=k_weights,
                positions=pos1d,
                cos_sin_cache=cos_sin_cache,
                q_size=q_size,
                kv_size=kv_size,
                num_q_heads=num_q_heads,
                num_kv_heads=num_kv_heads,
                head_dim=head_dim,
                rotary_dim=rotary_dim,
                attn_output_gate=attn_output_gate,
            )
            if gate is None:
                gate = q.new_empty((0,))
            return q, k, v, gate

        q_out = qkv.new_empty((n, q_size))
        k_out = qkv.new_empty((n, kv_size))
        v_out = qkv.new_empty((n, kv_size))
        gate_out = qkv.new_empty((n, q_size)) if attn_output_gate else qkv.new_empty((0,))
        for start in range(0, n, max_chunk):
            end = min(start + max_chunk, n)
            qc, kc, vc, gc = torch.ops.xspeedgate_ops.split_norm_rope_neox(
                qkv=qkv[start:end],
                q_weights=q_weights,
                k_weights=k_weights,
                positions=pos1d[start:end],
                cos_sin_cache=cos_sin_cache,
                q_size=q_size,
                kv_size=kv_size,
                num_q_heads=num_q_heads,
                num_kv_heads=num_kv_heads,
                head_dim=head_dim,
                rotary_dim=rotary_dim,
                attn_output_gate=attn_output_gate,
            )
            q_out[start:end] = qc
            k_out[start:end] = kc
            v_out[start:end] = vc
            if attn_output_gate and gc is not None:
                gate_out[start:end] = gc
        return q_out, k_out, v_out, gate_out

    def _safe_snr_fake(
        qkv: torch.Tensor,
        q_weights: torch.Tensor,
        k_weights: torch.Tensor,
        pos1d: torch.Tensor,
        cos_sin_cache: torch.Tensor,
        q_size: int,
        kv_size: int,
        num_q_heads: int,
        num_kv_heads: int,
        head_dim: int,
        rotary_dim: int,
        attn_output_gate: bool,
    ) -> tuple[torch.Tensor, torch.Tensor, torch.Tensor, torch.Tensor]:
        n = qkv.shape[0]
        gate = qkv.new_empty((n, q_size)) if attn_output_gate else qkv.new_empty((0,))
        return (
            qkv.new_empty((n, q_size)),
            qkv.new_empty((n, kv_size)),
            qkv.new_empty((n, kv_size)),
            gate,
        )

    direct_register_custom_op(
        op_name="gpuworks_safe_snr",
        op_func=_safe_snr,
        fake_impl=_safe_snr_fake,
    )
    return torch.ops.vllm.gpuworks_safe_snr


def patch_qwen3_next(mod) -> None:
    from . import flag, log, mark_patched, parse_int_env

    if not mark_patched("qwen3_next"):
        return

    import torch

    if flag("KL_OPT_PACKED_GDN", "1"):
        try:
            import kunlun_ops
            from vllm.forward_context import get_forward_context
            from vllm_kunlun.ops.mamba.causal_conv1d import causal_conv1d_update
            from vllm_kunlun.v1.attention.backends.gdn_attn import GDNAttentionMetadata

            packed_decode = getattr(
                kunlun_ops, "fused_recurrent_gated_delta_rule_packed_decode", None
            )
            gdn_cls = getattr(mod, "Qwen3NextGatedDeltaNet", None)
            if callable(packed_decode) and gdn_cls is not None:
                orig_forward_core = gdn_cls._forward_core

                def _fast_forward_core(self, mixed_qkv, b, a, core_attn_out):
                    forward_context = get_forward_context()
                    attn_metadata = forward_context.attn_metadata
                    if attn_metadata is None:
                        return
                    am = (
                        attn_metadata.get(self.prefix)
                        if isinstance(attn_metadata, dict)
                        else attn_metadata
                    )
                    if (
                        isinstance(am, GDNAttentionMetadata)
                        and am.spec_sequence_masks is None
                        and am.num_prefills == 0
                        and am.num_decodes > 0
                        and am.num_decodes == am.num_actual_tokens
                        and self.head_k_dim == 128
                        and self.head_v_dim == 128
                        and am.num_decodes < 2048
                    ):
                        num_actual = am.num_actual_tokens
                        conv_state = self.kv_cache[0]
                        ssm_state = self.kv_cache[1]
                        ns_idx = getattr(am, "non_spec_state_indices_tensor", None)
                        ns_idx_cpu = getattr(
                            am, "non_spec_state_indices_tensor_cpu", None
                        )
                        q_start_loc = getattr(am, "non_spec_query_start_loc", None)
                        if (
                            mixed_qkv.is_cuda
                            and b.is_cuda
                            and a.is_cuda
                            and conv_state.is_cuda
                            and ssm_state.is_cuda
                            and mixed_qkv.shape[0] >= num_actual
                            and mixed_qkv.dtype == torch.float16
                            and ssm_state.dtype in (torch.float16, torch.float32)
                            and ssm_state.is_contiguous()
                            and ns_idx is not None
                            and ns_idx.ndim == 1
                            and ns_idx.dtype == torch.int32
                            and ns_idx.shape[0] >= num_actual
                            and ns_idx_cpu is not None
                            and ns_idx_cpu.shape[0] >= num_actual
                            and q_start_loc is not None
                            and q_start_loc.shape[0] >= num_actual + 1
                        ):
                            conv_weights = self.conv1d.weight.view(
                                self.conv1d.weight.size(0), self.conv1d.weight.size(2)
                            )
                            mq = mixed_qkv[:num_actual]
                            mq = causal_conv1d_update(
                                mq,
                                conv_state,
                                conv_weights,
                                self.conv1d.bias,
                                self.activation,
                                conv_state_indices=ns_idx[:num_actual],
                                conv_state_indices_cpu=ns_idx_cpu[:num_actual],
                                validate_data=True,
                            )
                            if not mq.is_contiguous():
                                mq = mq.contiguous()
                            gdn_key = (
                                self.A_log.data_ptr(),
                                self.A_log._version,
                                self.A_log.device,
                                self.dt_bias.data_ptr(),
                                self.dt_bias._version,
                                self.dt_bias.device,
                            )
                            gf32 = getattr(self, "_kl_packed_gdn_f32", None)
                            if (
                                gf32 is None
                                or getattr(self, "_kl_packed_gdn_f32_key", None)
                                != gdn_key
                            ):
                                gf32 = (
                                    self.A_log.float().contiguous(),
                                    self.dt_bias.float().contiguous(),
                                )
                                self._kl_packed_gdn_f32 = gf32
                                self._kl_packed_gdn_f32_key = gdn_key
                            a_f32 = a[:num_actual].float()
                            if not a_f32.is_contiguous():
                                a_f32 = a_f32.contiguous()
                            b_f32 = b[:num_actual].float()
                            if not b_f32.is_contiguous():
                                b_f32 = b_f32.contiguous()
                            cu = q_start_loc[: num_actual + 1]
                            if not cu.is_contiguous():
                                cu = cu.contiguous()
                            si = ns_idx[:num_actual]
                            if not si.is_contiguous():
                                si = si.contiguous()
                            out = packed_decode(
                                gf32[0],
                                a_f32,
                                gf32[1],
                                mq.unsqueeze(0),
                                b_f32,
                                ssm_state,
                                si,
                                self.num_k_heads // self.tp_size,
                                use_qk_l2norm_in_kernel=True,
                                is_h0_transposed=True,
                                cu_seqlens=cu,
                            )
                            core_attn_out[:num_actual] = out.squeeze(0)
                            return
                    return orig_forward_core(self, mixed_qkv, b, a, core_attn_out)

                gdn_cls._forward_core = _fast_forward_core
                log("Enabled KL_OPT_PACKED_GDN (Qwen3NextGatedDeltaNet packed decode)")
        except Exception as exc:
            log(f"KL_OPT_PACKED_GDN failed (graceful fallback): {exc}")

    if flag("KL_OPT_FUSED_SNR", "1"):
        try:
            attn_cls = getattr(mod, "Qwen3NextAttention", None)
            nonfused_fn = getattr(mod, "_q38_attn_forward_nonfused", None)
            xsg_ops = getattr(torch.ops, "xspeedgate_ops", None)
            if (
                attn_cls is not None
                and xsg_ops is not None
                and hasattr(xsg_ops, "split_norm_rope_neox")
            ):
                fallback_fn = nonfused_fn if callable(nonfused_fn) else attn_cls.forward
                max_tokens = max(1, parse_int_env("KL_OPT_FUSED_SNR_MAX_TOKENS", 256))
                safe_snr_op = _ensure_safe_snr_op(max_tokens)

                def _safe_fused_snr(self, positions, output, hidden_states):
                    # xspeedgate_ops.split_norm_rope_neox only supports float16 inputs/weights.
                    # Static dtype checks avoid dynamic shape guards in Dynamo.
                    if (
                        not hidden_states.is_cuda
                        or hidden_states.shape[0] == 0
                        or not self.q_norm.weight.is_cuda
                        or not self.k_norm.weight.is_cuda
                        or not self.rotary_emb.cos_sin_cache.is_cuda
                        or hidden_states.dtype != torch.float16
                        or self.q_norm.weight.dtype != torch.float16
                        or self.k_norm.weight.dtype != torch.float16
                        or self.rotary_emb.cos_sin_cache.dtype != torch.float16
                    ):
                        return fallback_fn(self, positions, output, hidden_states)
                    qkv, _ = self.qkv_proj(hidden_states)
                    if not qkv.is_contiguous():
                        qkv = qkv.contiguous()
                    if positions.dim() == 1:
                        pos1d = (
                            positions if positions.is_contiguous() else positions.contiguous()
                        )
                    else:
                        pos1d = (
                            positions[0]
                            if positions[0].is_contiguous()
                            else positions[0].contiguous()
                        )
                    q, k, v, gate = safe_snr_op(
                        qkv,
                        self.q_norm.weight,
                        self.k_norm.weight,
                        pos1d,
                        self.rotary_emb.cos_sin_cache,
                        self.q_size,
                        self.kv_size,
                        self.num_heads,
                        self.num_kv_heads,
                        self.head_dim,
                        self.rotary_dim,
                        self.attn_output_gate,
                    )
                    attn_output = self.attn(q, k, v)
                    if self.attn_output_gate:
                        attn_output.mul_(torch.sigmoid(gate))
                    output[:], _ = self.o_proj(attn_output)

                attn_cls.forward = _safe_fused_snr
                log(
                    f"Enabled KL_OPT_FUSED_SNR "
                    f"(fp16-only custom-op chunked <= {max_tokens} tokens, zero graph breaks)"
                )
        except Exception as exc:
            log(f"KL_OPT_FUSED_SNR failed (graceful fallback): {exc}")


def patch_layernorm_guard(mod) -> None:
    from . import flag, log, mark_patched

    if not flag("KL_OPT_DIRECT_RMS_GATED", "1") or not mark_patched("layernorm_guard"):
        return

    import torch

    orig_rmsnorm_fn = getattr(mod, "rmsnorm_fn", None)
    c_ops = getattr(torch.ops, "_C", None)
    if orig_rmsnorm_fn is None or c_ops is None or not hasattr(c_ops, "rms_norm_gated"):
        return

    def _direct_rmsnorm_fn(
        x, weight, bias, z=None, eps=1e-6, group_size=None, norm_before_gate=True
    ):
        if (
            not torch.is_grad_enabled()
            and bias is None
            and z is not None
            and x.is_cuda
            and weight.is_cuda
            and z.is_cuda
            and x.dim() >= 1
            and 0 not in x.shape
        ):
            x_shape_og = x.shape
            x2 = x.reshape(-1, x.shape[-1])
            if x2.stride(-1) != 1:
                x2 = x2.contiguous()
            z2 = z.reshape(-1, z.shape[-1])
            if z2.stride(-1) != 1:
                z2 = z2.contiguous()
            w = weight if weight.is_contiguous() else weight.contiguous()
            y = torch.empty_like(x2)
            c_ops.rms_norm_gated(
                x2, y, z2, w, eps, group_size, norm_before_gate, True
            )
            return y.reshape(x_shape_og)
        return orig_rmsnorm_fn(x, weight, bias, z, eps, group_size, norm_before_gate)

    mod.rmsnorm_fn = _direct_rmsnorm_fn
    log("Enabled KL_OPT_DIRECT_RMS_GATED (inference-mode direct _C.rms_norm_gated)")


def patch_gdn_noninterleaved(mod) -> None:
    from . import flag, log, mark_patched

    if not flag("KL_OPT_ZERO_ALLOC_NORM", "1") or not mark_patched("gdn_noninterleaved"):
        return

    import torch

    cls = getattr(mod, "SigmoidGatedRMSNorm", None)
    c_ops = getattr(torch.ops, "_C", None)
    if cls is None or c_ops is None or not hasattr(c_ops, "rmsnorm"):
        return
    orig_fwd = cls.forward

    def _fast_sigmoid_norm(self, x, z=None):
        if (
            getattr(mod, "_Q38_GDN_FUSED", False)
            and z is not None
            and x.is_cuda
            and z.is_cuda
            and self.weight.is_cuda
            and x.dim() == 2
            and x.shape[0] > 0
            and x.is_contiguous()
        ):
            out = torch.empty_like(x)
            c_ops.rmsnorm(x, self.weight, out, self.eps)
            out.mul_(torch.sigmoid(z))
            return out
        return orig_fwd(self, x, z)

    cls.forward = _fast_sigmoid_norm
    log("Enabled KL_OPT_ZERO_ALLOC_NORM (SigmoidGatedRMSNorm)")


def patch_topk_topp_sampler(mod) -> None:
    from . import flag, log, mark_patched

    if not flag("KL_OPT_FAST_EXP", "1") or not mark_patched("topk_topp_sampler"):
        return

    import torch
    import xspeedgate_ops  # noqa: F401

    xsg_ops = getattr(torch.ops, "xspeedgate_ops", None)
    if xsg_ops is None or not hasattr(xsg_ops, "inplace_exponential"):
        return
    orig_random_sample = getattr(mod, "random_sample", None)

    def _fast_random_sample(probs, generators):
        if orig_random_sample is not None and (not probs.is_cuda or probs.shape[0] == 0):
            return orig_random_sample(probs, generators)
        q = torch.empty_like(probs)
        if len(generators) != probs.shape[0]:
            xsg_ops.inplace_exponential(q)
        if generators:
            for i, generator in generators.items():
                xsg_ops.inplace_exponential(q[i], generator=generator)
        return probs.div_(q).argmax(dim=-1).view(-1)

    mod.random_sample = _fast_random_sample
    log("Enabled KL_OPT_FAST_EXP (xspeedgate_ops.inplace_exponential)")
