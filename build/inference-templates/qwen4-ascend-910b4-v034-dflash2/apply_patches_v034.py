#!/usr/bin/env python3
"""Clean, idempotent patches for Qwen4-35B-A3B on Ascend 910B4 with vllm-ascend 0.34.0rc1 + CANN 9.3."""
import pathlib
import shutil

HERE = pathlib.Path(__file__).resolve().parent


def patch_file(path_str: str, replacements: list[tuple[str, str]], marker: str) -> None:
    p = pathlib.Path(path_str)
    text = p.read_text()
    if marker in text:
        print(f"[patch] already applied: {path_str}")
        return
    for old, new in replacements:
        assert old in text, f"[patch] target snippet not found in {path_str}:\n{old[:240]}"
        assert text.count(old) == 1, f"[patch] target snippet matched {text.count(old)}x in {path_str}"
        text = text.replace(old, new, 1)
    p.write_text(text)
    print(f"[patch] applied successfully ({marker}): {path_str}")


# 1. Zero-overhead SupportsEagle3 block_input_post auxiliary hidden-state tapping in Qwen4Exp
patch_file(
    "/vllm-workspace/vllm/vllm/models/qwen4_exp/amd/model.py",
    [
        (
            "    MultiModalEmbeddings,\n    SupportsHCSP,\n    SupportsLoRA,\n",
            "    MultiModalEmbeddings,\n    SupportsEagle3,\n    SupportsHCSP,\n    SupportsLoRA,\n",
        ),
        (
            "        query_start_loc: torch.Tensor | None,\n"
            "        ngram_context: torch.Tensor | None,\n"
            "    ) -> tuple[torch.Tensor, torch.Tensor, torch.Tensor]:",
            "        query_start_loc: torch.Tensor | None,\n"
            "        ngram_context: torch.Tensor | None,\n"
            "        return_aux_block_input: bool = False,\n"
            "    ) -> tuple[torch.Tensor, ...]:",
        ),
        (
            "        if self.use_hc_sequence_parallel:\n"
            "            # Positions retain the full token axis for both text and MRoPE inputs.\n"
            "            block_input = sp_all_gather(block_input)[: positions.shape[-1]]\n"
            "        if self.layer_type == \"linear_attention\":",
            "        if self.use_hc_sequence_parallel:\n"
            "            # Positions retain the full token axis for both text and MRoPE inputs.\n"
            "            block_input = sp_all_gather(block_input)[: positions.shape[-1]]\n"
            "        aux_block_input = block_input if return_aux_block_input else None\n"
            "        if self.layer_type == \"linear_attention\":",
        ),
        (
            "        return hidden_states, mlp_out, injection\n\n\nclass Qwen4ExpMixtureOfExperts",
            "        if return_aux_block_input:\n"
            "            return hidden_states, mlp_out, injection, aux_block_input\n"
            "        return hidden_states, mlp_out, injection\n\n\nclass Qwen4ExpMixtureOfExperts",
        ),
        (
            "        else:\n            self._mtp_hidden_buffer = None\n\n    def embed_input_ids(",
            "        else:\n            self._mtp_hidden_buffer = None\n"
            "        self.aux_hidden_state_layers: tuple[int, ...] = ()  # QWEN4_DFLASH2_ZERO_OVERHEAD_TAP\n\n"
            "    def embed_input_ids(",
        ),
        (
            "        full_num_tokens = positions.shape[-1]\n"
            "        block_output = None\n"
            "        injection = None\n"
            "        last_layer = None\n"
            "        for layer_idx, layer in islice(\n"
            "            enumerate(self.layers), self.start_layer, self.end_layer\n"
            "        ):\n"
            "            last_layer = layer\n"
            "            hidden_states, block_output, injection = layer(\n"
            "                hidden_states=hidden_states,\n"
            "                prev_block_output=block_output,\n"
            "                prev_injection=injection,\n"
            "                positions=positions,\n"
            "                input_ids=input_ids,\n"
            "                query_start_loc=query_start_loc,\n"
            "                ngram_context=ngram_context,\n"
            "            )",
            "        full_num_tokens = positions.shape[-1]\n"
            "        block_output = None\n"
            "        injection = None\n"
            "        last_layer = None\n"
            "        aux_hidden_states: list[torch.Tensor] = []\n"
            "        for layer_idx, layer in islice(\n"
            "            enumerate(self.layers), self.start_layer, self.end_layer\n"
            "        ):\n"
            "            last_layer = layer\n"
            "            capture_aux = layer_idx in self.aux_hidden_state_layers\n"
            "            layer_out = layer(\n"
            "                hidden_states=hidden_states,\n"
            "                prev_block_output=block_output,\n"
            "                prev_injection=injection,\n"
            "                positions=positions,\n"
            "                input_ids=input_ids,\n"
            "                query_start_loc=query_start_loc,\n"
            "                ngram_context=ngram_context,\n"
            "                return_aux_block_input=capture_aux,\n"
            "            )\n"
            "            if capture_aux:\n"
            "                hidden_states, block_output, injection, aux_h = layer_out\n"
            "                aux_hidden_states.append(aux_h)\n"
            "            else:\n"
            "                hidden_states, block_output, injection = layer_out",
        ),
        (
            "            num_tokens = multi_hidden.shape[0]\n"
            "            self._mtp_hidden_buffer[:num_tokens].copy_(multi_hidden)\n"
            "        return sample_hidden_states\n",
            "            num_tokens = multi_hidden.shape[0]\n"
            "            self._mtp_hidden_buffer[:num_tokens].copy_(multi_hidden)\n"
            "        if aux_hidden_states:\n"
            "            return sample_hidden_states, aux_hidden_states\n"
            "        return sample_hidden_states\n",
        ),
        (
            "class Qwen4ExpForCausalLM(\n    nn.Module,\n    HasInnerState,\n    SupportsHCSP,",
            "class Qwen4ExpForCausalLM(\n    nn.Module,\n    HasInnerState,\n    SupportsEagle3,\n    SupportsHCSP,",
        ),
        (
            "    def get_mtp_target_hidden_states(self) -> torch.Tensor | None:\n"
            "        return self.model._mtp_hidden_buffer\n",
            "    def set_aux_hidden_state_layers(self, layers: tuple[int, ...]) -> None:\n"
            "        self.model.aux_hidden_state_layers = layers\n\n"
            "    def get_eagle3_default_aux_hidden_state_layers(self) -> tuple[int, ...]:\n"
            "        num_layers = len(self.model.layers)\n"
            "        return (2, num_layers // 2, num_layers - 3)\n\n"
            "    def get_mtp_target_hidden_states(self) -> torch.Tensor | None:\n"
            "        return self.model._mtp_hidden_buffer\n",
        ),
        (
            "class Qwen4ExpForConditionalGeneration(\n    Qwen3_5ForConditionalGeneration,\n    HasInnerState,\n    SupportsHCSP,",
            "class Qwen4ExpForConditionalGeneration(\n    Qwen3_5ForConditionalGeneration,\n    HasInnerState,\n    SupportsEagle3,\n    SupportsHCSP,",
        ),
        (
            "    def get_mtp_target_hidden_states(self) -> torch.Tensor | None:\n"
            "        return self.language_model.get_mtp_target_hidden_states()\n",
            "    def set_aux_hidden_state_layers(self, layers: tuple[int, ...]) -> None:\n"
            "        self.language_model.set_aux_hidden_state_layers(layers)\n\n"
            "    def get_eagle3_default_aux_hidden_state_layers(self) -> tuple[int, ...]:\n"
            "        return self.language_model.get_eagle3_default_aux_hidden_state_layers()\n\n"
            "    def get_mtp_target_hidden_states(self) -> torch.Tensor | None:\n"
            "        return self.language_model.get_mtp_target_hidden_states()\n",
        ),
    ],
    marker="QWEN4_DFLASH2_ZERO_OVERHEAD_TAP",
)

# 2. Avoid target AscendModelSlimConfig quantization collision on unquantized BF16 DFlash2 draft model (v0.34.0rc1)
patch_file(
    "/vllm-workspace/vllm/vllm/v1/worker/gpu/spec_decode/dflash/utils.py",
    [
        (
            "        load_config=get_pp_safe_draft_load_config(get_draft_load_config(vllm_config)),\n    )",
            "        load_config=get_pp_safe_draft_load_config(get_draft_load_config(vllm_config)),\n"
            "        quant_config=(\n"
            "            None\n"
            "            if draft_model_config.quantization is None\n"
            "            else vllm_config.quant_config\n"
            "        ),  # QWEN4_DFLASH2_UNQUANT_DRAFT_PATCH\n    )",
        ),
    ],
    marker="QWEN4_DFLASH2_UNQUANT_DRAFT_PATCH",
)

# 3. 1D index_select avoids AI_CPU Index fallback in n-gram context preparation
patch_file(
    "/vllm-workspace/vllm/vllm/models/qwen4_exp/amd/model_state.py",
    [
        (
            "        context_tokens = req_states.all_token_ids.gpu[\n"
            "            request_indices.unsqueeze(1), token_indices\n"
            "        ]",
            "        # QWEN4_NGRAM_1D_GATHER_PATCH: 1D index_select avoids AI_CPU Index fallback on Ascend\n"
            "        _all_tok = req_states.all_token_ids.gpu\n"
            "        _flat_idx = request_indices.unsqueeze(1) * _all_tok.shape[1] + token_indices\n"
            "        context_tokens = _all_tok.reshape(-1).index_select(0, _flat_idx.reshape(-1)).reshape_as(token_indices)",
        ),
    ],
    marker="QWEN4_NGRAM_1D_GATHER_PATCH",
)

# 4. Allow "dflash" speculative method for Qwen4Exp
patch_file(
    "/vllm-workspace/vllm/vllm/model_executor/models/config.py",
    [
        (
            "        if spec_config is not None and spec_config.method not in {\n"
            "            \"mtp\",\n"
            "            \"ngram\",\n"
            "            \"ngram_gpu\",\n"
            "        }:",
            "        if spec_config is not None and spec_config.method not in {\n"
            "            \"mtp\",\n"
            "            \"ngram\",\n"
            "            \"ngram_gpu\",\n"
            "            \"dflash\",  # QWEN4_DFLASH2_ALLOW_METHOD_PATCH\n"
            "        }:",
        ),
    ],
    marker="QWEN4_DFLASH2_ALLOW_METHOD_PATCH",
)

# 5. Enable flash_attn_npu_3 (FA3) for Qwen4 DFlash2 draft model
patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/platform.py",
    [
        (
            "            and target_text_config.model_type in (\"glm_moe_dsa\", \"glm5_next_text\")\n"
            "            and \"DFlash2DraftModel\" in (spec.draft_model_config.architectures or ())",
            "            and target_text_config.model_type in (\"glm_moe_dsa\", \"glm5_next_text\", \"qwen4_exp_text\")  # QWEN4_DFLASH2_FA3_PATCH\n"
            "            and \"DFlash2DraftModel\" in (spec.draft_model_config.architectures or ())",
        ),
    ],
    marker="QWEN4_DFLASH2_FA3_PATCH",
)

# 6. Skip synchronous CPU length sync for Qwen4 + DFlash2 + FA3 (eliminates 14.6ms aten::copy_ stall)
patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/worker/v2/model_runner.py",
    [
        (
            "            and self.model_config.hf_text_config.model_type in (\"glm_moe_dsa\", \"glm5_next_text\")\n"
            "            and spec.draft_model_config is not None\n"
            "            and \"DFlash2DraftModel\" in (spec.draft_model_config.architectures or [])",
            "            and self.model_config.hf_text_config.model_type in (\"glm_moe_dsa\", \"glm5_next_text\", \"qwen4_exp_text\")  # QWEN4_DFLASH2_SKIP_CPU_SYNC_PATCH\n"
            "            and spec.draft_model_config is not None\n"
            "            and \"DFlash2DraftModel\" in (spec.draft_model_config.architectures or [])",
        ),
    ],
    marker="QWEN4_DFLASH2_SKIP_CPU_SYNC_PATCH",
)

# 7. Fused Ascend Triton kernel for DFlash2 grouped causal conv (taps=2)
shutil.copy(
    HERE / "dflash2_fast_conv.py",
    "/vllm-workspace/vllm-ascend/vllm_ascend/models/dflash2_fast_conv.py",
)
patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/models/qwen3_dflash2.py",
    [
        (
            "class DFlashGroupedConv(UpstreamDFlashGroupedConv):\n"
            "    def _convolve(self, hidden_states: torch.Tensor, delta: torch.Tensor, side: int) -> torch.Tensor:\n"
            "        return _grouped_conv(\n"
            "            hidden_states,\n"
            "            delta,\n"
            "            self.base_kernel[side],\n"
            "            self.block_size,\n"
            "            self.num_groups,\n"
            "            self.group_size,\n"
            "            self.taps,\n"
            "        )",
            "class DFlashGroupedConv(UpstreamDFlashGroupedConv):\n"
            "    def _convolve(self, hidden_states: torch.Tensor, delta: torch.Tensor, side: int) -> torch.Tensor:\n"
            "        # QWEN4_DFLASH2_FAST_CONV_PATCH\n"
            "        if self.taps == 2 and hidden_states.device.type == \"npu\":\n"
            "            from vllm_ascend.models.dflash2_fast_conv import dflash2_fast_grouped_conv\n"
            "            return dflash2_fast_grouped_conv(\n"
            "                hidden_states,\n"
            "                delta,\n"
            "                self.base_kernel[side],\n"
            "                self.block_size,\n"
            "                self.num_groups,\n"
            "                self.group_size,\n"
            "            )\n"
            "        return _grouped_conv(\n"
            "            hidden_states,\n"
            "            delta,\n"
            "            self.base_kernel[side],\n"
            "            self.block_size,\n"
            "            self.num_groups,\n"
            "            self.group_size,\n"
            "            self.taps,\n"
            "        )",
        ),
    ],
    marker="QWEN4_DFLASH2_FAST_CONV_PATCH",
)

# 8. Linear EP range mask (eliminates 40x IndexCheck+Index per step)
patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/ops/fused_moe/token_dispatcher.py",
    [
        (
            "        if expert_map is not None:\n"
            "            global_num_experts = len(expert_map) + global_redundant_expert_num\n"
            "            mask = expert_map[topk_ids] != -1\n"
            "            topk_weights = topk_weights * mask\n"
            "            first_expert_idx = get_ep_group().rank_in_group * self.num_experts_local\n"
            "            last_expert_idx = first_expert_idx + self.num_experts_local",
            "        if expert_map is not None:\n"
            "            # QWEN4_EP_LINEAR_MASK_PATCH\n"
            "            global_num_experts = len(expert_map) + global_redundant_expert_num\n"
            "            first_expert_idx = get_ep_group().rank_in_group * self.num_experts_local\n"
            "            last_expert_idx = first_expert_idx + self.num_experts_local\n"
            "            if global_redundant_expert_num == 0:\n"
            "                if first_expert_idx == 0:\n"
            "                    mask = topk_ids < last_expert_idx\n"
            "                elif last_expert_idx == global_num_experts:\n"
            "                    mask = topk_ids >= first_expert_idx\n"
            "                else:\n"
            "                    mask = (topk_ids >= first_expert_idx) & (topk_ids < last_expert_idx)\n"
            "            else:\n"
            "                mask = expert_map[topk_ids] != -1\n"
            "            topk_weights = topk_weights.to(hidden_states.dtype).masked_fill(~mask, 0)",
        ),
    ],
    marker="QWEN4_EP_LINEAR_MASK_PATCH",
)

# 9. Zero-HBM r0-aliased + unified block_size=1152 DFlash2 KV cache + merged eagle groups + PLE merged into GDN Group 0
patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/attention/flash_attention_v3.py",
    [
        (
            "    @staticmethod\n"
            "    def get_supported_kernel_block_sizes(kv_cache_spec=None) -> list[int]:\n"
            "        return [128]",
            "    @staticmethod\n"
            "    def get_supported_kernel_block_sizes(kv_cache_spec=None) -> list[int]:\n"
            "        # QWEN4_DFLASH2_R0_ALIASED_KV_PATCH\n"
            "        return [128, 256, 384, 512, 640, 768, 896, 1024, 1152]",
        ),
    ],
    marker="QWEN4_DFLASH2_R0_ALIASED_KV_PATCH",
)

# 9b. Allow merging 1-layer PLE MambaSpec with GDN MambaSpec in MambaSpec.is_uniform_with_collection
patch_file(
    "/vllm-workspace/vllm/vllm/v1/kv_cache_interface.py",
    [
        (
            "            and spec.page_size_bytes == self.page_size_bytes\n"
            "            and spec.state_alignment == self.state_alignment\n",
            "            # QWEN4_MERGE_PLE_INTO_GDN_PATCH: allow 1-layer PLE (private dense tensor) to share GDN Group 0 block table\n"
            "            and (spec.page_size_bytes == self.page_size_bytes or min(len(spec.shapes), len(self.shapes)) == 1)\n"
            "            and spec.state_alignment == self.state_alignment\n",
        ),
    ],
    marker="QWEN4_MERGE_PLE_INTO_GDN_PATCH",
)

patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/models/qwen4_exp/cache_config.py",
    [
        (
            "HIDDEN: Final = \"hidden\"",
            "HIDDEN: Final = \"hidden\"\nDFLASH_KV: Final = \"dflash_kv\"  # QWEN4_DFLASH2_R0_ALIASED_KV_PATCH",
        ),
        (
            "            GDN: \"r1\",\n        }[self.owner(layer_name).role]",
            "            GDN: \"r1\",\n            DFLASH_KV: \"r0\",\n        }[self.owner(layer_name).role]",
        ),
        (
            "def _classify_spec(layer_name: str, spec: KVCacheSpec) -> str | None:\n"
            "    if isinstance(spec, HiddenStateCacheSpec):\n"
            "        return HIDDEN\n",
            "def _classify_spec(layer_name: str, spec: KVCacheSpec) -> str | None:\n"
            "    if (\n"
            "        type(spec).__name__ in (\"SlidingWindowSpec\", \"SlidingWindowMLASpec\")\n"
            "        or (getattr(spec, \"sliding_window\", None) is not None and not layer_name.endswith(\".raw_key_cache\"))\n"
            "    ):\n"
            "        return DFLASH_KV\n"
            "    if isinstance(spec, HiddenStateCacheSpec):\n"
            "        return HIDDEN\n",
        ),
        (
            "        PLE: [],\n        HIDDEN: [],\n    }",
            "        PLE: [],\n        HIDDEN: [],\n        DFLASH_KV: [],\n    }",
        ),
        (
            "    owner_roles = (*required, PLE)",
            "    owner_roles = (*required, PLE, DFLASH_KV)",
        ),
        (
            "    for role in (GDN, PLE, HIDDEN):",
            "    for role in (GDN, PLE, HIDDEN, DFLASH_KV):",
        ),
        (
            "    for role in (GDN, PLE):\n"
            "        for layer_name, _ in role_members[role]:\n"
            "            key = (role, owner_group_ids[layer_name])\n"
            "            state_group_sizes[key] = state_group_sizes.get(key, 0) + 1",
            "    # PLE uses private dense tensor, never consumes an r0 slot\n"
            "    for role in (GDN, DFLASH_KV):\n"
            "        for layer_name, _ in role_members[role]:\n"
            "            key = (role, owner_group_ids[layer_name])\n"
            "            state_group_sizes[key] = state_group_sizes.get(key, 0) + 1",
        ),
        (
            "            slot = group_slots.get(group_id, 0) if role in (GDN, PLE) else ordinal",
            "            slot = group_slots.get(group_id, 0) if role in (GDN, PLE, DFLASH_KV) else ordinal",
        ),
        (
            "        GDN: \"r1\",\n    }",
            "        GDN: \"r1\",\n        DFLASH_KV: \"r0\",\n    }",
        ),
        (
            "    groups = _merge_qsa_composite_groups(groups, kv_cache_spec, *owners)\n"
            "    groups = _merge_mamba_state_groups(groups, len(owners[0]))",
            "    groups = _merge_qsa_composite_groups(groups, kv_cache_spec, *owners)\n"
            "    groups = _merge_mamba_state_groups(groups, len(owners[0]))\n"
            "    # Merge identical DFlash2 eagle sliding-window KV groups into 1 group\n"
            "    _eagle_buckets: dict[tuple, list[int]] = {}\n"
            "    for _idx, _grp in enumerate(groups):\n"
            "        if _grp.layer_names and all((not n.startswith(\"language_model.\")) and n.endswith(\".self_attn.attn\") for n in _grp.layer_names):\n"
            "            _eagle_buckets.setdefault((_grp.kv_cache_spec, _grp.is_eagle_group), []).append(_idx)\n"
            "    _drop_e: set[int] = set()\n"
            "    _repl_e: dict[int, KVCacheGroupSpec] = {}\n"
            "    for (_spec, _is_eagle), _idxs in _eagle_buckets.items():\n"
            "        if len(_idxs) > 1:\n"
            "            _names = [n for _i in _idxs for n in groups[_i].layer_names]\n"
            "            _repl_e[_idxs[0]] = KVCacheGroupSpec(_names, _spec, is_eagle_group=_is_eagle)\n"
            "            _drop_e.update(_idxs[1:])\n"
            "    if _drop_e:\n"
            "        groups = [_repl_e.get(_i, _g) for _i, _g in enumerate(groups) if _i not in _drop_e]\n"
            "    # Share block table of first GDN group with PLE (both MambaManager, PLE uses private tensor)\n"
            "    _ple_idx = None\n"
            "    _gdn_idx = None\n"
            "    for _i, _g in enumerate(groups):\n"
            "        _sp = _g.kv_cache_spec\n"
            "        _lmap = _sp.kv_cache_specs if isinstance(_sp, UniformTypeKVCacheSpecs) else {n: _sp for n in _g.layer_names}\n"
            "        if _lmap and all(isinstance(v, MambaSpec) and len(v.shapes) == 1 for v in _lmap.values()):\n"
            "            _ple_idx = _i\n"
            "        elif _gdn_idx is None and _lmap and all(isinstance(v, MambaSpec) and len(v.shapes) == 2 for v in _lmap.values()):\n"
            "            _gdn_idx = _i\n"
            "    if _ple_idx is not None and _gdn_idx is not None and _ple_idx != _gdn_idx:\n"
            "        _pg, _gg = groups[_ple_idx], groups[_gdn_idx]\n"
            "        _pmap = _pg.kv_cache_spec.kv_cache_specs if isinstance(_pg.kv_cache_spec, UniformTypeKVCacheSpecs) else {n: _pg.kv_cache_spec for n in _pg.layer_names}\n"
            "        _gmap = _gg.kv_cache_spec.kv_cache_specs if isinstance(_gg.kv_cache_spec, UniformTypeKVCacheSpecs) else {n: _gg.kv_cache_spec for n in _gg.layer_names}\n"
            "        _comb = {**_gmap, **_pmap}\n"
            "        _uni = UniformTypeKVCacheSpecs.from_specs(_comb)\n"
            "        if _uni is not None:\n"
            "            groups[_gdn_idx] = KVCacheGroupSpec(list(_comb), _uni, is_eagle_group=_gg.is_eagle_group)\n"
            "            groups.pop(_ple_idx)",
        ),
    ],
    marker="QWEN4_DFLASH2_R0_ALIASED_KV_PATCH",
)

patch_file(
    "/vllm-workspace/vllm-ascend/vllm_ascend/worker/v2/attn_utils.py",
    [
        (
            "                if owner.role != HIDDEN:",
            "                if owner.role == \"dflash_kv\":\n"
            "                    # QWEN4_DFLASH2_R0_ALIASED_KV_PATCH\n"
            "                    assert isinstance(kv_cache_spec, AttentionSpec)\n"
            "                    region = qwen4_cache_layout.region(\"r0\")\n"
            "                    half_bytes = (\n"
            "                        kv_cache_spec.block_size\n"
            "                        * kv_cache_spec.num_kv_heads\n"
            "                        * kv_cache_spec.head_size\n"
            "                        * get_dtype_size(kv_cache_spec.dtype)\n"
            "                    )\n"
            "                    if 2 * half_bytes > region.page_size_bytes:\n"
            "                        raise ValueError(\n"
            "                            f\"DFlash2 r0 page overflow: 2*{half_bytes} > {region.page_size_bytes}\"\n"
            "                        )\n"
            "                    item_shape = (\n"
            "                        kv_cache_spec.block_size,\n"
            "                        kv_cache_spec.num_kv_heads,\n"
            "                        kv_cache_spec.head_size,\n"
            "                    )\n"
            "                    k_view = make_slab_view(\n"
            "                        raw_slab,\n"
            "                        dtype=kv_cache_spec.dtype,\n"
            "                        num_blocks=kv_cache_config.num_blocks,\n"
            "                        item_shape=item_shape,\n"
            "                        storage_offset=slot_offset + region.offset,\n"
            "                        block_stride=region.block_stride,\n"
            "                    )\n"
            "                    v_view = make_slab_view(\n"
            "                        raw_slab,\n"
            "                        dtype=kv_cache_spec.dtype,\n"
            "                        num_blocks=kv_cache_config.num_blocks,\n"
            "                        item_shape=item_shape,\n"
            "                        storage_offset=slot_offset + region.offset + half_bytes,\n"
            "                        block_stride=region.block_stride,\n"
            "                    )\n"
            "                    kv_caches[layer_name] = (k_view, v_view)\n"
            "                    continue\n"
            "                if owner.role != HIDDEN:",
        ),
    ],
    marker="QWEN4_DFLASH2_R0_ALIASED_KV_PATCH",
)

# 10. Replicated DFlash2 5 layers (disable_tp=True): eliminates 10 PCIe PHB hcom_allReduce_ calls per step
patch_file(
    "/vllm-workspace/vllm/vllm/model_executor/models/qwen3_dflash.py",
    [
        (
            "        tp_size = get_tensor_model_parallel_world_size()\n"
            "        self.total_num_heads = num_heads",
            "        # QWEN4_DFLASH2_REPLICATED_PATCH: replicate tiny 5-layer DFlash2 to eliminate 10 PCIe AllReduces/step\n"
            "        tp_size = 1\n"
            "        self.total_num_heads = num_heads",
        ),
        (
            "        self.qkv_proj = QKVParallelLinear(\n"
            "            hidden_size,\n"
            "            self.head_dim,\n"
            "            self.total_num_heads,\n"
            "            self.total_num_kv_heads,\n"
            "            bias=attention_bias,\n"
            "            quant_config=quant_config,\n"
            "            prefix=f\"{prefix}.qkv_proj\",\n"
            "        )\n"
            "        self.o_proj = RowParallelLinear(\n"
            "            self.total_num_heads * self.head_dim,\n"
            "            hidden_size,\n"
            "            bias=attention_bias,  # DFlash has o_proj bias when using attention bias\n"
            "            quant_config=quant_config,\n"
            "            prefix=f\"{prefix}.o_proj\",\n"
            "        )",
            "        self.qkv_proj = QKVParallelLinear(\n"
            "            hidden_size,\n"
            "            self.head_dim,\n"
            "            self.total_num_heads,\n"
            "            self.total_num_kv_heads,\n"
            "            bias=attention_bias,\n"
            "            quant_config=quant_config,\n"
            "            prefix=f\"{prefix}.qkv_proj\",\n"
            "            disable_tp=True,\n"
            "        )\n"
            "        self.o_proj = RowParallelLinear(\n"
            "            self.total_num_heads * self.head_dim,\n"
            "            hidden_size,\n"
            "            bias=attention_bias,  # DFlash has o_proj bias when using attention bias\n"
            "            quant_config=quant_config,\n"
            "            prefix=f\"{prefix}.o_proj\",\n"
            "            disable_tp=True,\n"
            "        )",
        ),
        (
            "        self.mlp = Qwen3MLP(\n"
            "            hidden_size=self.hidden_size,\n"
            "            intermediate_size=config.intermediate_size,\n"
            "            hidden_act=config.hidden_act,\n"
            "            quant_config=quant_config,\n"
            "            prefix=f\"{prefix}.mlp\",\n"
            "        )",
            "        from vllm.model_executor.layers.linear import MergedColumnParallelLinear\n"
            "        from vllm.model_executor.layers.activation import SiluAndMul\n"
            "        class _ReplicatedDFlashMLP(nn.Module):\n"
            "            def __init__(self_m):\n"
            "                super().__init__()\n"
            "                self_m.gate_up_proj = MergedColumnParallelLinear(\n"
            "                    self.hidden_size, [config.intermediate_size] * 2, bias=False,\n"
            "                    quant_config=quant_config, prefix=f\"{prefix}.mlp.gate_up_proj\", disable_tp=True,\n"
            "                )\n"
            "                self_m.down_proj = RowParallelLinear(\n"
            "                    config.intermediate_size, self.hidden_size, bias=False,\n"
            "                    quant_config=quant_config, prefix=f\"{prefix}.mlp.down_proj\", disable_tp=True,\n"
            "                )\n"
            "                self_m.act_fn = SiluAndMul()\n"
            "            def forward(self_m, x):\n"
            "                x, _ = self_m.gate_up_proj(x)\n"
            "                x = self_m.act_fn(x)\n"
            "                x, _ = self_m.down_proj(x)\n"
            "                return x\n"
            "        self.mlp = _ReplicatedDFlashMLP()",
        ),
    ],
    marker="QWEN4_DFLASH2_REPLICATED_PATCH",
)

# 11. Ascend-compatible Triton QSA indexer metadata builder (replaces slow PyTorch fallback)
_p_qsa = pathlib.Path("/vllm-workspace/vllm-ascend/vllm_ascend/models/qwen4_exp/qsa.py")
assert _p_qsa.is_file(), f"[patch] target file not found: {_p_qsa}"
_qsa_txt = _p_qsa.read_text()
assert "qsa_indexer" in _qsa_txt, f"[patch] expected qsa_indexer reference in {_p_qsa}"
shutil.copy(
    HERE / "qsa_metadata_ascend.py",
    "/vllm-workspace/vllm-ascend/vllm_ascend/ops/triton/qwen4_exp/qsa_metadata_ascend.py",
)
if "# QSA_META_TRITON_PATCH" in _qsa_txt:
    print(f"[patch] already applied: {_p_qsa}")
else:
    _p_qsa.write_text(
        _qsa_txt
        + "\n# QSA_META_TRITON_PATCH\n"
        + "from vllm_ascend.ops.triton.qwen4_exp.qsa_metadata_ascend import "
        + "build_qsa_metadata_ascend as _asc_build_qsa_metadata\n"
        + "qsa_indexer.build_qsa_metadata = _asc_build_qsa_metadata\n"
    )
    print("[patch] applied successfully (QSA_META_TRITON_PATCH): qsa.py")


print("[patch] ALL v0.34.0rc1 CANN 9.3 DFlash2 overlays installed cleanly.")
