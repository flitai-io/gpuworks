"""Apply Ling's selected token indices to the ordinary BF16 MLA cache."""

import logging
from dataclasses import replace

import torch

from sglang.srt.layers.attention.base_attn_backend import (
    AttentionBackend,
    SharedReadEnds,
)
from sglang.srt.layers.attention.ling.csa_metadata import transform_ling_csa_indices
from sglang.srt.runtime_context import get_exec, get_spec

logger = logging.getLogger(__name__)


class LingCSABackend(AttentionBackend):
    """DSA sub-backends for compressed Ling index pages and shared MLA KV."""

    def __init__(self, runner):
        self.token_to_kv_pool = runner.token_to_kv_pool
        self.req_to_token_pool = runner.req_to_token_pool
        self.runner_ids = runner.runner_ids
        # Allocate once, outside capture. Padding and idle requests use slot 0.
        spec = get_spec()
        if spec.speculative_algorithm == "DSPARK":
            self.token_to_kv_pool.ling_csa_cache.ensure_verify_workspace(
                spec.speculative_num_draft_tokens
            )
            self._verify_indexers = self._bind_verify_indexers(runner.model)
            self.commit_verify_state = self._commit_verify_state
        self.kv_cache_dtype = runner.kv_cache_dtype
        self.data_type = runner.dtype
        kernel = get_exec().kernel
        # Explicit FA3 uses direct sparse MLA. The DSA backend uses paged
        # FA3 only when selected for decode.
        direct_sparse = kernel.attention_backend == "fa3"
        self.dsa_prefill_impl = (
            "flashmla_sparse" if direct_sparse else kernel.dsa_prefill_backend
        )
        self.dsa_decode_impl = (
            "flashmla_sparse" if direct_sparse else kernel.dsa_decode_backend
        )
        self.num_splits = int(get_exec().deterministic.enable_deterministic_inference)
        logger.info(
            "Ling CSA DSA backend prefill=%s decode=%s",
            self.dsa_prefill_impl,
            self.dsa_decode_impl,
        )

    def _bind_verify_indexers(self, model):
        # VL and text wrappers both expose the local decoder through .model.
        while hasattr(model, "model") and not hasattr(model, "layers"):
            model = model.model
        if not hasattr(model, "layers"):
            raise RuntimeError("Ling CSA verify could not locate the decoder layers")
        return {
            layer_id: model.layers[layer_id].attention.indexer
            for layer_id in self.token_to_kv_pool.ling_csa_cache.pending
        }

    def _commit_verify_state(self, *, req_pool_indices, prefix_lens, commit_lens):
        """Consolidate each compressed index layer after DSpark acceptance."""
        from sglang.srt.layers.attention.ling.csa_indexer import csa_act_quant as act_quant
        from sglang.srt.layers.attention.ling.csa_ops import update_verify_pending

        cache = self.token_to_kv_pool.ling_csa_cache
        slots = req_pool_indices.long()
        generations = cache.generations[slots]
        active = slots > 0
        for layer_id, indexer in self._verify_indexers.items():
            update_verify_pending(
                cache.get_verify_workspace(layer_id),
                cache.get_pending(layer_id),
                indexer.wk_gate_ape if indexer.weighted_pooling else None,
                self.req_to_token_pool.req_to_token,
                cache.compress_ratio,
                request_slots=slots,
                generations=generations,
                prefix_lens=prefix_lens,
                active=active,
                commit_lens=commit_lens,
                apply_completed=lambda completed, idx=indexer, layer=layer_id: (
                    idx.store_completed_blocks(completed, cache, layer, act_quant)
                ),
            )

    def shared_read_ends(self, fm):
        # The indexer reads slot generations during replay. Verify reads them
        # and the request table again after replay, so keep the scheduler fence
        # until the commit finishes to prevent premature slot reuse.
        if fm.is_decode():
            return SharedReadEnds.POST_REPLAY
        return SharedReadEnds.UNKNOWN

    def init_cuda_graph_state(self, max_bs, max_num_tokens):
        # The first indexer builds the shared metadata from static graph inputs.
        # Its device operations are captured and rerun on every decode replay.
        pass

    def get_cuda_graph_seq_len_fill_value(self):
        return 1

    def forward_extend(
        self,
        q,
        k,
        v,
        layer,
        forward_batch,
        save_kv_cache=True,
        *,
        q_rope,
        k_rope,
        topk_indices,
        **kwargs,
    ):
        # Target verification enters through extend, but each query has its
        # own causal prefix and uses the configured DSA decode backend.
        if forward_batch.forward_mode.is_target_verify():
            return self.forward_decode(
                q,
                k,
                v,
                layer,
                forward_batch,
                save_kv_cache,
                q_rope=q_rope,
                k_rope=k_rope,
                topk_indices=topk_indices,
            )
        return ling_sparse_mla(
            layer, forward_batch, q, q_rope, k, k_rope, topk_indices, save_kv_cache
        )

    def forward_decode(
        self,
        q,
        k,
        v,
        layer,
        forward_batch,
        save_kv_cache=True,
        *,
        q_rope,
        k_rope,
        topk_indices,
        **kwargs,
    ):
        if q.shape[0] == 0:
            return q
        if self.dsa_decode_impl == "flashmla_sparse":
            return ling_sparse_mla(
                layer, forward_batch, q, q_rope, k, k_rope, topk_indices, save_kv_cache
            )
        from sglang.kernels.ops.attention.flash_attention import flash_attn_with_kvcache

        kv = _store_and_read_kv(layer, forward_batch, k, k_rope, save_kv_cache)
        meta = forward_batch.ling_csa_metadata
        # FA3 consumes one token per page after expanding logical CSA IDs.
        slots = transform_ling_csa_indices(
            topk_indices, meta, meta.real_page_table, page_size=64
        )
        lengths = meta.valid_counts.to(torch.int32)
        cu_q = torch.arange(len(q) + 1, dtype=torch.int32, device=q.device)
        cu_k = torch.nn.functional.pad(lengths.cumsum(0, dtype=torch.int32), (1, 0))
        latent = layer.v_head_dim
        return flash_attn_with_kvcache(
            q=q_rope,
            qv=q,
            k_cache=kv[:, :, latent:].unsqueeze(1),
            v_cache=kv[:, :, :latent].unsqueeze(1),
            page_table=slots,
            cache_seqlens=lengths,
            cu_seqlens_q=cu_q,
            cu_seqlens_k_new=cu_k,
            max_seqlen_q=1,
            softmax_scale=layer.scaling,
            causal=True,
            softcap=layer.logit_cap,
            num_splits=self.num_splits,
        )


def ling_sparse_mla(layer, batch, q, q_rope, k, k_rope, indices, save_kv_cache):
    if q.shape[0] == 0:
        return q
    from sglang.srt.runtime_context import get_platform

    is_sail = bool(getattr(get_platform(), "is_sail", False))
    if is_sail:
        from sglang.srt.hardware_backend.sail.attention.flash_mla import (
            flash_mla_sparse_fwd,
        )
    else:
        from sglang.kernels.ops.attention.flash_mla_interface import (
            flash_mla_sparse_fwd,
        )

    kv = _store_and_read_kv(layer, batch, k, k_rope, save_kv_cache)
    metadata = batch.ling_csa_metadata
    sm = torch.cuda.get_device_capability(q.device)[0]
    # A long prefill would otherwise materialize int64 mapping temporaries and
    # a padded [tokens, 128, 576] query for the entire chunk at once.
    chunk_rows = 1024
    meta_rows = metadata.visible_lengths.numel()
    need_slice_meta = len(q) > chunk_rows or len(q) < meta_rows
    result = (
        torch.empty_like(q, memory_format=torch.contiguous_format)
        if len(q) > chunk_rows
        else None
    )
    for start in range(0, len(q), chunk_rows):
        rows = slice(start, min(start + chunk_rows, len(q)))
        layout = (
            metadata
            if not need_slice_meta
            else replace(
                metadata,
                visible_lengths=metadata.visible_lengths[rows],
                query_request_indices=metadata.query_request_indices[rows],
                real_page_table=(
                    metadata.real_page_table[rows]
                    if metadata.is_target_verify
                    else metadata.real_page_table
                ),
            )
        )
        slots = transform_ling_csa_indices(
            indices[rows], layout, layout.real_page_table, page_size=64
        )
        output = _flash_sparse(
            q[rows],
            q_rope[rows],
            kv,
            slots,
            layer.scaling,
            sm,
            flash_mla_sparse_fwd,
            is_sail=is_sail,
        )
        if result is None:
            return output
        result[rows] = output
        del output
    return result


def _flash_sparse(q, q_rope, kv, slots, scale, sm_major, kernel, *, is_sail=False):
    """Run sparse MLA; on SAIL use fast flash_mla_with_kvcache for small decode/verify batches
    and unpadded flash_mla_sparse_fwd for larger batches."""
    rows, heads, latent = q.shape
    if is_sail:
        query = torch.empty(
            (rows, heads, latent + q_rope.shape[-1]), dtype=q.dtype, device=q.device
        )
        query[:, :, :latent] = q
        query[:, :, latent:] = q_rope
        if rows <= 8:
            from sglang.srt.hardware_backend.sail.attention.flash_mla import (
                flash_mla_with_kvcache,
                get_mla_metadata,
            )

            # Reshape flat [n_kv, 1, D] buffer into [num_pages, 64, 1, D] view for
            # SAIL flash_mla_with_kvcache (3.6x faster at rows=1, 1.4x at rows=5).
            n_kv = kv.shape[0]
            if n_kv >= 64 and n_kv % 64 == 0:
                kv_paged = kv.view(n_kv // 64, 64, 1, kv.shape[-1])
                sched_meta, num_splits = get_mla_metadata(None)
                output, _ = flash_mla_with_kvcache(
                    q=query.unsqueeze(0),
                    k_cache=kv_paged,
                    block_table=None,
                    cache_seqlens=None,
                    head_dim_v=latent,
                    tile_scheduler_metadata=sched_meta,
                    num_splits=num_splits,
                    softmax_scale=scale,
                    causal=False,
                    indices=slots.unsqueeze(0),
                )
                return output.squeeze(0)
        output, _, _ = kernel(
            q=query,
            kv=kv,
            indices=slots.unsqueeze(1),
            sm_scale=scale,
            d_v=latent,
        )
        return output
    tile = 128 if sm_major >= 10 else 64
    outputs = []
    for start in range(0, heads, tile):
        count = min(tile, heads - start)
        query = q.new_zeros((rows, tile, latent + q_rope.shape[-1]))
        query[:, :count, :latent] = q[:, start : start + count]
        query[:, :count, latent:] = q_rope[:, start : start + count]
        output, _, _ = kernel(
            q=query,
            kv=kv,
            indices=slots.unsqueeze(1),
            sm_scale=scale,
            d_v=latent,
        )
        outputs.append(output[:, :count])
    return outputs[0] if len(outputs) == 1 else torch.cat(outputs, dim=1)


def _store_and_read_kv(layer, batch, k, k_rope, save_kv_cache):
    from sglang.srt.mem_cache.memory_pool import KVWriteLoc
    from sglang.srt.model_executor.forward_context import get_kv_layers

    layers = get_kv_layers()
    if save_kv_cache:
        layers.layer(layer.layer_id).store_mla(
            layer, KVWriteLoc.for_layer(batch, layer), k, k_rope
        )
    return layers.read(layer.layer_id).key()
