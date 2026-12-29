"""MoE decode and MTP speculative decoding runtime hooks for vLLM-Kunlun."""
from __future__ import annotations


def patch_kunlun_ops_moe(mod) -> None:
    from . import flag, log, mark_patched, parse_int_env

    if not flag("KL_OPT_FUSED_MOE_DECODE", "0") or not mark_patched("kunlun_ops_moe"):
        return

    import torch
    import xspeedgate_ops  # noqa: F401

    cls = getattr(mod, "KunlunOps", None)
    if cls is None or not hasattr(cls, "fused_moe"):
        return
    xsg_ops = getattr(torch.ops, "xspeedgate_ops", None)
    c_ops = getattr(torch.ops, "_C", None)
    if xsg_ops is None or c_ops is None:
        return
    if not (
        hasattr(xsg_ops, "fused_moe")
        and hasattr(xsg_ops, "moe_pre_small")
        and hasattr(xsg_ops, "moe_active_expert_balance")
        and hasattr(c_ops, "moe_softmax_topk_norm")
        and hasattr(c_ops, "moe_fc")
        and hasattr(c_ops, "moe_post")
        and hasattr(c_ops, "silu_and_mul")
    ):
        return

    max_m_topk = parse_int_env("KL_OPT_FUSED_MOE_MAX_M_TOPK", 400)
    bf16_max_m = parse_int_env("KL_OPT_MOE_DECODE_MAX_M", 256)
    orig_fused_moe = cls.fused_moe
    _dequant_ones_cache: dict[tuple[object, int], torch.Tensor] = {}

    def _get_dequant_ones(device, m: int, topk: int) -> torch.Tensor:
        key = (device, topk)
        buf = _dequant_ones_cache.get(key)
        if buf is None or buf.shape[0] < m:
            alloc_m = max(m, 512)
            buf = torch.ones((alloc_m, topk), dtype=torch.float32, device=device)
            _dequant_ones_cache[key] = buf
        return buf[:m]

    @staticmethod
    def _fast_fused_moe(
        hidden_states,
        w1,
        w2,
        router_logits,
        ep_rank,
        moe_top_k,
        renormalize,
        inplace=False,
        use_grouped_topk=False,
        num_expert_group=None,
        topk_group=None,
        w1_bias=None,
        w2_bias=None,
        scoring_func="softmax",
        e_score_correction_bias=None,
        **extra_kwargs,
    ):
        if (
            not extra_kwargs
            and renormalize
            and w1_bias is None
            and w2_bias is None
            and ep_rank == 0
            and not use_grouped_topk
            and scoring_func == "softmax"
            and e_score_correction_bias is None
            and hidden_states.is_cuda
            and w1.is_cuda
            and w2.is_cuda
            and router_logits.is_cuda
            and hidden_states.dim() == 2
            and w1.dim() == 3
            and w2.dim() == 3
            and w1.dtype == hidden_states.dtype
            and w2.dtype == hidden_states.dtype
            and hidden_states.shape[0] > 0
            and moe_top_k > 0
            and w1.shape[2] == hidden_states.shape[1]
            and w2.shape[1] == hidden_states.shape[1]
            and w1.shape[1] % 2 == 0
        ):
            m, n = hidden_states.shape
            global_num_experts = w1.shape[0]
            # Path A (FP16 only): xspeedgate_ops.fused_moe single-kernel decode.
            # BF16 raises "fusedmoe only support Float16".
            if hidden_states.dtype == torch.float16 and m * moe_top_k < max_m_topk:
                normed_score = torch.empty(
                    (m, moe_top_k), dtype=torch.float32, device=hidden_states.device
                )
                topk_ids = torch.empty(
                    (m, moe_top_k), dtype=torch.int32, device=hidden_states.device
                )
                c_ops.moe_softmax_topk_norm(
                    x=router_logits.to(torch.float),
                    normed_score=normed_score,
                    topk_index=topk_ids,
                    block_statistic=None,
                    stable=True,
                )
                sorted_tokens_idx, sorted_tokens_num_lod, _ = xsg_ops.moe_pre_small(
                    topk_ids, global_num_experts, False, False, hidden_states
                )
                experts_num_lod = xsg_ops.moe_active_expert_balance(
                    topk_ids, global_num_experts, False
                )
                out = xsg_ops.fused_moe(
                    hidden_states,
                    w1,
                    w2,
                    normed_score.to(hidden_states.dtype),
                    sorted_tokens_num_lod,
                    sorted_tokens_idx,
                    experts_num_lod,
                )
                return out.sum(1)

            # Path B (BF16 / larger FP16 decode): eliminate dead block_statistic zero-fill
            # and per-layer torch.ones(dequant_scale). Keep act=None + silu_and_mul because
            # torch.ops._C.moe_fc(act="SWISH_GLU") corrupts BF16 logits on XRE 5.0.21.46.
            if (
                hidden_states.dtype in (torch.float16, torch.bfloat16)
                and m <= bf16_max_m
                and m * moe_top_k <= 768
            ):
                hidden_dim = w2.shape[1]
                normed_score = torch.empty(
                    (m, moe_top_k), dtype=torch.float32, device=hidden_states.device
                )
                topk_ids = torch.empty(
                    (m, moe_top_k), dtype=torch.int32, device=hidden_states.device
                )
                c_ops.moe_softmax_topk_norm(
                    x=router_logits.to(torch.float),
                    normed_score=normed_score,
                    topk_index=topk_ids,
                    block_statistic=None,
                    stable=True,
                )
                sorted_tokens_idx, sorted_tokens_num_lod, moe_expand = (
                    xsg_ops.moe_pre_small(
                        topk_ids,
                        global_num_experts,
                        index_have_neg=False,
                        sort_mode=True,
                        x=hidden_states,
                    )
                )
                moe_expand = moe_expand.reshape(m * moe_top_k, hidden_dim)
                y = torch.empty(
                    (m, moe_top_k, w1.shape[1]),
                    dtype=hidden_states.dtype,
                    device=hidden_states.device,
                )
                c_ops.moe_fc(
                    x=moe_expand,
                    weight=w1,
                    sorted_tokens_num_lod=sorted_tokens_num_lod,
                    sorted_tokens_idx=sorted_tokens_idx,
                    moe_topk=moe_top_k,
                    y=y,
                    topk_ids=topk_ids,
                    act=None,
                )
                out1 = torch.empty(
                    (m, moe_top_k, w1.shape[1] // 2),
                    dtype=hidden_states.dtype,
                    device=hidden_states.device,
                )
                c_ops.silu_and_mul(out1, y)
                out1_2d = out1.reshape(-1, out1.shape[-1])
                out = torch.empty(
                    (m, moe_top_k, w2.shape[1]),
                    dtype=hidden_states.dtype,
                    device=hidden_states.device,
                )
                c_ops.moe_fc(
                    x=out1_2d,
                    weight=w2,
                    sorted_tokens_num_lod=sorted_tokens_num_lod,
                    sorted_tokens_idx=sorted_tokens_idx,
                    moe_topk=moe_top_k,
                    y=out,
                    topk_ids=topk_ids,
                    act=None,
                )
                output = torch.empty(
                    (m, n), dtype=hidden_states.dtype, device=hidden_states.device
                )
                dequant_scale = _get_dequant_ones(hidden_states.device, m, moe_top_k)
                c_ops.moe_post(
                    x=out,
                    moe_index=sorted_tokens_idx.view(m, moe_top_k),
                    normed_scale=normed_score,
                    dequant_scale=dequant_scale,
                    y=output,
                )
                return output
        return orig_fused_moe(
            hidden_states,
            w1,
            w2,
            router_logits,
            ep_rank,
            moe_top_k,
            renormalize,
            inplace=inplace,
            use_grouped_topk=use_grouped_topk,
            num_expert_group=num_expert_group,
            topk_group=topk_group,
            w1_bias=w1_bias,
            w2_bias=w2_bias,
            scoring_func=scoring_func,
            e_score_correction_bias=e_score_correction_bias,
            **extra_kwargs,
        )

    cls.fused_moe = _fast_fused_moe
    log(
        f"Enabled KL_OPT_FUSED_MOE_DECODE "
        f"(fp16 fused_moe M*topk < {max_m_topk}, bf16 clean act=None M <= {bf16_max_m})"
    )


def patch_mtp_proposer(mod) -> None:
    from . import flag, log, mark_patched

    if not mark_patched("mtp_proposer"):
        return

    if flag("KL_OPT_MTP_VERIFIER", "1"):
        try:
            from vllm_kunlun.registration.qwen4_mtp_ops import register_verifier

            register_verifier(mod)
            log("Enabled KL_OPT_MTP_VERIFIER (llm_base_proposer)")
        except Exception as exc:
            log(f"KL_OPT_MTP_VERIFIER failed (graceful fallback): {exc}")

    if flag("KL_OPT_LOCAL_ARGMAX", "1"):
        try:
            for name, obj in vars(mod).items():
                if (
                    isinstance(obj, type)
                    and getattr(obj, "__module__", "") == mod.__name__
                    and hasattr(obj, "_greedy_sample")
                ):
                    orig_greedy = obj._greedy_sample

                    def _make_fast_greedy(orig_fn):
                        def _fast_greedy_sample(self, hidden_states):
                            if not getattr(self, "use_heterogeneous_vocab", False):
                                model = getattr(self, "model", None)
                                lp = getattr(model, "logits_processor", None)
                                lm_head = getattr(model, "lm_head", None)
                                if (
                                    lp is not None
                                    and lm_head is not None
                                    and hasattr(lp, "get_top_tokens")
                                ):
                                    return lp.get_top_tokens(lm_head, hidden_states)
                            return orig_fn(self, hidden_states)

                        return _fast_greedy_sample

                    obj._greedy_sample = _make_fast_greedy(orig_greedy)
                    log(
                        f"Enabled KL_OPT_LOCAL_ARGMAX "
                        f"({name}._greedy_sample -> LogitsProcessor.get_top_tokens)"
                    )
                    break
        except Exception as exc:
            log(f"KL_OPT_LOCAL_ARGMAX failed (graceful fallback): {exc}")

    if flag("KL_OPT_MTP_FULL_GRAPH", "0"):
        try:
            from vllm.config import CUDAGraphMode

            for name, obj in vars(mod).items():
                if (
                    isinstance(obj, type)
                    and getattr(obj, "__module__", "") == mod.__name__
                    and hasattr(obj, "initialize_cudagraph_keys")
                ):
                    orig_init_cg = obj.initialize_cudagraph_keys

                    def _make_full_cg_init(orig_fn):
                        def _full_cg_init(self, cudagraph_mode):
                            if (
                                not self.speculative_config.enforce_eager
                                and cudagraph_mode == CUDAGraphMode.FULL_AND_PIECEWISE
                            ):
                                self.cudagraph_dispatcher.initialize_cudagraph_keys(
                                    CUDAGraphMode.FULL_AND_PIECEWISE
                                )
                                log(
                                    "MTP draft cudagraph keys initialized as FULL_AND_PIECEWISE"
                                )
                                return
                            return orig_fn(self, cudagraph_mode)

                        return _full_cg_init

                    obj.initialize_cudagraph_keys = _make_full_cg_init(orig_init_cg)
                    log(
                        f"Enabled KL_OPT_MTP_FULL_GRAPH ({name}.initialize_cudagraph_keys)"
                    )
                    break
        except Exception as exc:
            log(f"KL_OPT_MTP_FULL_GRAPH failed (graceful fallback): {exc}")


def patch_gpu_model_runner(mod) -> None:
    from . import flag, log, mark_patched

    if not flag("KL_OPT_MTP_VERIFIER", "1") or not mark_patched("gpu_model_runner"):
        return

    fn = getattr(mod, "update_num_computed_tokens_for_batch_change", None)
    if fn is not None and hasattr(fn, "__wrapped__"):
        mod.update_num_computed_tokens_for_batch_change = fn.__wrapped__
        log("Enabled KL_OPT_MTP_VERIFIER (unwrapped Triton update_num_computed_tokens)")
