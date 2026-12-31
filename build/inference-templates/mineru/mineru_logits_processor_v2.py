# SPDX-License-Identifier: Apache-2.0
"""MinerU's no-repeat n-gram constraint for vLLM Model Runner V2."""

from __future__ import annotations

from typing import TYPE_CHECKING

from vllm.v1.worker.gpu.sample.logits_processor import LogitsProcessor

if TYPE_CHECKING:
    import torch
    from vllm.config import VllmConfig
    from vllm.sampling_params import SamplingParams
    from vllm.v1.worker.gpu.sample.logits_processor import LogitsContext, LogitsProcRequestState


class MinerUNoRepeatNGramLogitsProcessor(LogitsProcessor):
    def __init__(self, vllm_config: VllmConfig, req_states: LogitsProcRequestState):
        if vllm_config.speculative_config is not None:
            raise ValueError("The MinerU no-repeat n-gram processor requires ordinary decoding.")
        self.req_states = req_states
        self.ngram_sizes = [0] * req_states.max_num_reqs

    def add_request(self, req_idx: int, sampling_params: SamplingParams) -> bool:
        extra_args = sampling_params.extra_args or {}
        raw = extra_args.get("no_repeat_ngram_size", 0)
        if isinstance(raw, bool):
            size = 0
        else:
            try:
                size = int(raw)
            except (TypeError, ValueError, OverflowError):
                size = 0
        self.ngram_sizes[req_idx] = max(0, size)
        return size > 0

    def apply(self, logits: torch.Tensor, ctx: LogitsContext) -> torch.Tensor:
        histories = self.req_states.all_token_ids.gpu
        vocab_size = logits.shape[-1]
        if vocab_size == 0:
            return logits
        # Ordinary decoding has one logits row per batch position. The host
        # lengths are exact on this path, so no GPU readback is needed.
        for row, slot in enumerate(ctx.idx_mapping_np):
            size = self.ngram_sizes[slot]
            start = int(self.req_states.prompt_len.np[slot])
            end = int(ctx.seq_lens_upper_bound_np[row])
            if size == 0 or end - start < size:
                continue
            output = histories[slot, start:end]
            prefix = output[end - start - size + 1:]
            # Bound the temporary match matrix even for very large n-grams.
            for windows in output.unfold(0, size, 1).split(max(1, 1_048_576 // size)):
                matches = (windows[:, :-1] == prefix).all(dim=1)
                banned = windows[:, -1].long()
                valid = (banned >= 0) & (banned < vocab_size)
                # Keep scatter indices within [0, vocab_size - 1] without a
                # host sync; out-of-range tokens get +inf (no-op under amin).
                safe_indices = banned.clamp(0, vocab_size - 1)
                updates = logits.new_full(matches.shape, float("inf"))
                updates.masked_fill_(matches & valid, -float("inf"))
                logits[row].scatter_reduce_(
                    0, safe_indices, updates, reduce="amin", include_self=True
                )
        return logits
