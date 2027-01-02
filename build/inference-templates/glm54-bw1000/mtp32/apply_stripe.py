"""GLM-5.4 BF16 HSW cache. Valid only with the pinned GPUWorks r5 base asset."""

from pathlib import Path
from importlib.util import find_spec

MARK = "# GPUWORKS_GLM54_STRIPES_V7"


def once(s, a, b):
    if s.count(a) != 1:
        raise ValueError(f"Unexpected r5 source near {a[:90]!r}")
    return s.replace(a, b)


def insert(s, anchor, text, count=1, after=False):
    if s.count(anchor) != count:
        raise ValueError(f"Unexpected SGLang structure near {anchor[:70]!r}")
    return s.replace(anchor, anchor + text if after else text + anchor)


def pool_patch(s):
    start = s.index("class MLATokenToKVPool(KVCache):")
    end = s.index("class MLATokenToKVPoolFP4(", start)
    piece = s[start:end]
    piece = insert(
        piece,
        "    def _create_buffers(self):\n",
        """        self._peers = None
        if self.layer_num == 106 and self.use_dsa:
            from sglang.srt.mem_cache.glm54_hsw_kv import LayerPeers
            from sglang.srt.mem_cache.glm54_hsw_stripes import StripeKV
            self._peers = LayerPeers(self)
            self.kv_buffer = self._peers.buffers
            self._peers.local = StripeKV(self, self._peers)
            print(f"GLM HSW resident MLA bytes (arena, staging, local rows, metadata): {self._peers.local.resident_bytes()}", flush=True)
            return
""",
        after=True,
    )
    piece = insert(
        piece,
        "        self._write_mla_kv_buffer(\n",
        """        if self._peers is not None:
            return self._peers.local.store(self, layer_id, loc, cache_k_nope, cache_k_rope)
""",
    )
    piece = insert(
        piece,
        "        if cache_k.shape[-1] < self.kv_cache_dim:",
        """        if self._peers is not None:
            return self._peers.local.store(self, layer_id, loc, cache_k, None)
""",
        count=2,
    )
    piece = insert(
        piece,
        "        for kv_cache in self.kv_buffer:\n            kv_cache[tgt_loc_flat]",
        """        if self._peers is not None:
            return self._peers.local.move(tgt_loc_flat, src_loc_flat)
""",
    )
    piece = insert(
        piece,
        "    def get_kv_size_bytes(self):\n",
        """        # @@ Only the sharded pool has local staging and remote IPC views.
        peers = getattr(self, "_peers", None)
        if peers is not None:
            return peers.local.resident_bytes()
""",
        after=True,
    )
    k = piece.index("    def load_cpu_copy(")
    a = "        for layer_id in range(self.layer_num):\n"
    piece = piece[:k] + insert(
        piece[k:],
        a,
        """            if self._peers is not None:
                self._peers.local.reset(layer_id)
                if not self._peers.owns(layer_id):
                    continue
""",
        after=True,
    )
    return s[:start] + piece + s[end:]


def filter_host(s):
    if MARK in s:
        return s
    a = "        self._is_dummy = isinstance(buffer_info, MLAHostAllocation)\n"
    s = once(
        s,
        a,
        a
        + """        if not self._is_dummy and buffer_info.device_layer_num == 106:
            from sglang.srt.distributed.parallel_state import get_tp_group
            import torch.distributed as dist
            tp = get_tp_group().cpu_group
            n, rank = dist.get_world_size(tp), dist.get_rank(tp)
            if n != 8 or len(buffer_info.layer_indices) != 106 or buffer_info.scales is not None:
                raise RuntimeError("Expected GLM TP8 direct MLA host mirrors")
            layers = buffer_info.layer_indices[rank::n]
            buffer_info = msgspec.structs.replace(
                buffer_info,
                layer_indices=layers,
                buffers=buffer_info.buffers[rank::n],
                data_ptrs=buffer_info.data_ptrs[rank::n].contiguous(),
            )
            target_layer_num = len(layers)
            print(f"GLM HSW HiCache owner rank={rank}, physical MLA layers={target_layer_num}", flush=True)
""",
    )
    return s


def budget_patch(s):
    start = "        self._cell_size = self._compute_cell_size(kvc, num_layers)\n"
    s = insert(
        s,
        start,
        """        base_cell = self._cell_size
""",
        after=True,
    )
    return insert(
        s,
        "    def _compute_cell_size(\n        self,\n        kvc: KVCacheConfigurator,\n        num_layers: int,\n",
        """
        if num_layers == 106 and not kvc.is_draft_worker:
            from sglang.srt.mem_cache.glm54_hsw_layout import adjust_budget
            index = self._compute_dsa_indexer_cell_size(kvc=kvc, num_layers=num_layers)
            self._cell_size, reserve = adjust_budget(
                self._cell_size, base_cell - index, num_layers, kvc.page_size,
                get_parallel().attn_tp_size, kvc.pp_size
            )
            self._fixed_overhead_bytes += reserve
            print(f"GLM HSW KV bytes/token={self._cell_size}, fixed={reserve}", flush=True)

""",
    )


def host_patch(s):
    return insert(
        filter_host(s),
        "\n        device_layer_id = 0 if is_draft else layer_id\n",
        """        # @@ Only the patched target pool has a peer layout.
        peers = getattr(device_pool, "_peers", None)
        if peers is not None and not is_draft:
            peers.local.reset(layer_id)
""",
        after=True,
    )


def dsa_patch(s):
    route = """
        # @@ The draft model uses the stock pool.
        peers = getattr(self.token_to_kv_pool, "_peers", None)
        if peers is not None and dsa_impl == "flashmla_sparse":
            kv_cache, page_table_1 = peers.local.read(
                layer.layer_id, kv_cache, page_table_1, self, forward_batch
            )
"""
    a = """                prefix_slots=page_table_1,
                sm_scale=layer.scaling,
                v_head_dim=layer.v_head_dim,
                q_nope=q_nope,
                q_rope=q_rope,
            )
"""
    return insert(s, a, route, count=2, after=True)


def loop_patch(s):
    a = "    if can_use_split_mla(q_nope, q_rope, prefix_kv, prefix_slots, current_kv, current_slots, v_head_dim):"
    return insert(
        s,
        a,
        """    # @@ The draft model uses the stock pool.
    peers = getattr(backend.token_to_kv_pool, "_peers", None)
    if peers is not None:
        prefix_kv, prefix_slots = peers.local.read(
            layer.loop_prefix_layer_id, prefix_kv, prefix_slots, backend, forward_batch
        )
        current_kv, current_slots = peers.local.read(
            layer.layer_id, current_kv, current_slots, backend, forward_batch, secondary=True
        )
""",
    )


def indexer_patch(s):
    # Restrict this policy to the GLM Loop checkpoint. Other models and
    # explicit index_init_tokens/index_local_tokens settings keep r5 behavior.
    s = insert(
        s,
        "        self.num_init_tokens = self.num_local_tokens = 0\n",
        """        # @@ The full model and its nested text config have different tags.
        self._bw_glm_long_context = _is_hcu and getattr(config, "model_type", "") in (
            "glm_loop", "glm_loop_text"
        )
""",
        after=True,
    )
    return insert(
        s,
        "        if self.num_init_tokens == 0 and self.num_local_tokens == 0:\n",
        """            if self._bw_glm_long_context and logits.size(1) > self.index_topk:
                from sglang.srt.layers.attention.dsa.glm54_keep_edges import keep_edges
                keep_edges(logits, lengths, row_starts)
""",
        after=True,
    )


def schedule_patch(s):
    # Keep the stock interval counter. In this single-TP group, sample the
    # threshold when a new window starts, rather than after each short reply.
    return once(
        s,
        "        if running_batch.batch_size() < self.prefill_decode_interval_min_bs:\n",
        """        bs = running_batch.batch_size()
        entering = self._prefill_decode_interval_remaining == self.prefill_decode_interval
        # An empty batch must never hold up queued work. Attention DP keeps
        # its original per-rank admission rule before the synchronization.
        if bs < self.prefill_decode_interval_min_bs and (
            entering or not bs or self.attn_dp_enabled
        ):
""",
    )


def transform(s, fn):
    if MARK in s:
        return s
    return fn(s) + "\n" + MARK + "\n"


if __name__ == "__main__":
    root = Path(find_spec("sglang").origin).parent / "srt"
    edits = {
        root / "managers/scheduler.py": schedule_patch,
        root / "mem_cache/memory_pool.py": pool_patch,
        root / "mem_cache/pool_host/mla.py": host_patch,
        root / "model_executor/pool_configurator.py": budget_patch,
        root / "layers/attention/dsa_backend.py": dsa_patch,
        root / "layers/attention/dsa/hcu_dsa_loop.py": loop_patch,
        root / "layers/attention/dsa/dsa_indexer.py": indexer_patch,
    }
    updates = {p: transform(p.read_text(), fn) for p, fn in edits.items()}
    for name in ("glm54_hsw_kv.py", "glm54_hsw_stripes.py", "glm54_hsw_layout.py"):
        updates[root / "mem_cache" / name] = Path(__file__).with_name(name).read_text()
    edges = "glm54_keep_edges.py"
    updates[root / "layers/attention/dsa" / edges] = (
        Path(__file__).with_name(edges).read_text()
    )
    for p, data in updates.items():
        compile(data, str(p), "exec")
    for p, data in updates.items():
        p.write_text(data)
    print("GLM BF16 HSW striped KV with local staging enabled")
