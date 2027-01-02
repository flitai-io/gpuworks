"""CPU coverage of the exact slot functions used by the HSW Triton kernels."""

import os
import unittest
from unittest.mock import Mock, patch

from mtp32 import apply_stripe
from mtp32.glm54_hsw_layout import (
    LAYERS,
    PAGE,
    ROW,
    TP,
    adjust_budget,
    hot_rows,
    hot_tag_slice,
    move_source,
    stripe_owner,
)


class StripeTest(unittest.TestCase):
    def test_no_remote_alias_or_page_relocation_change(self):
        # Test every offset, including the two-layer tail of the second bank.
        for i in range(PAGE):
            physical = []
            for layer in range(LAYERS):
                mask = 7 if layer < 104 else 1
                index = stripe_owner(layer, i, mask)
                self.assertEqual(index, stripe_owner(layer, 3200 * PAGE + i, mask))
                self.assertEqual(index // TP, layer // TP)
                physical.append(index)
            self.assertEqual(sorted(physical), list(range(LAYERS)))

    def test_restore_invalidates_tail_tags_on_every_rank(self):
        layers = range(LAYERS)
        for rank in range(TP):
            for callbacks in (layers, layers[rank::TP]):
                with self.subTest(rank=rank, callbacks=len(callbacks)):
                    stale = set(layers)
                    for layer in callbacks:
                        stale.difference_update(layers[hot_tag_slice(layer)])
                    self.assertEqual(stale, set())

        # Keep the preceding group hot. A tail-only callback needn't flush it.
        self.assertEqual(hot_tag_slice(95), slice(88, 96))
        for layer in range(96, 104):
            self.assertEqual(hot_tag_slice(layer), slice(96, 106))
        for layer in (104, 105):
            self.assertEqual(hot_tag_slice(layer), slice(104, 106))

    def test_host_restore_invalidates_before_skipping_unowned_layers(self):
        source = """\
class Host:
    def configure(self, buffer_info):
        self._is_dummy = isinstance(buffer_info, MLAHostAllocation)

    def load(self, device_pool, layer_id, is_draft=False):
        device_layer_id = 0 if is_draft else layer_id
        if not is_draft and layer_id not in self._target_layer_indices:
            return
        return device_layer_id
"""
        # @@ Exercise the injected hook without importing SGLang or Triton.
        ns = {}
        exec(apply_stripe.host_patch(source), ns)
        host = ns["Host"]()
        host._target_layer_indices = range(2, LAYERS, TP)
        pool = Mock()
        self.assertIsNone(host.load(pool, 104))
        self.assertEqual(host.load(pool, LAYERS, is_draft=True), 0)
        pool._peers.local.reset.assert_called_once_with(104)

    def test_accepted_draft_moves_between_any_two_offsets(self):
        for base, mask in [(0, 7), (96, 7), (104, 1)]:
            for layer in range(base, base + mask + 1):
                for old in range(64, 128):
                    for new in range(256, 320):
                        at = stripe_owner(layer, new, mask)
                        self.assertEqual(
                            move_source(at, old, new, mask),
                            stripe_owner(layer, old, mask),
                        )

    def test_budget_includes_both_loop_banks_and_preserves_unshared_caches(self):
        main = LAYERS * ROW
        extra = 23 * 256 + ROW
        with patch.dict(os.environ, GPUWORKS_HSW_HOT_ROWS="10240"):
            cell, fixed = adjust_budget(main + extra, main, LAYERS, PAGE, TP, 1)
            self.assertEqual(cell, extra + (14 + 2) * ROW + 1)
            self.assertEqual(
                fixed,
                LAYERS * 10240 * (ROW + 4)
                + 10240 * 4
                + PAGE * (16 * ROW + 1)
                + LAYERS * 8,
            )
            with self.assertRaises(ValueError):
                adjust_budget(main - 1, main, LAYERS, PAGE, TP, 1)
            for bad in [
                (105, 64, 8, 1, main),
                (106, 64, 4, 2, main),
                (106, 64, 8, 1, LAYERS * 656),
                (106, 128, 8, 1, main),
            ]:
                layers, page, tp, pp, target = bad
                with self.assertRaises(ValueError):
                    adjust_budget(main + extra, target, layers, page, tp, pp)
        for wrong in ("-1", "129", "16384"):
            with patch.dict(os.environ, GPUWORKS_HSW_HOT_ROWS=wrong):
                with self.assertRaises(ValueError):
                    hot_rows()

    def test_long_context_policy_preserves_explicit_indexer_settings(self):
        source = """class Indexer:
    def __init__(self, config):
        self.num_init_tokens = self.num_local_tokens = 0
        if config is not None:
            self.num_init_tokens = config.init
            self.num_local_tokens = config.local

    def select(self, logits, lengths, row_starts):
        if self.num_init_tokens == 0 and self.num_local_tokens == 0:
            return logits
        return self.native_policy(logits)
"""
        once = apply_stripe.transform(source, apply_stripe.indexer_patch)
        compile(once, "synthetic_indexer.py", "exec")
        self.assertEqual(once.count("keep_edges(logits, lengths, row_starts)"), 1)
        self.assertIn(
            "if self.num_init_tokens == 0 and self.num_local_tokens == 0:\n            if self._bw_glm_long_context",
            once,
        )
        self.assertEqual(apply_stripe.transform(once, apply_stripe.indexer_patch), once)

    def test_decode_window_releases_idle_and_expires(self):
        from types import SimpleNamespace

        source = """def defer(self, running_batch):
        if self._prefill_decode_interval_remaining == 0:
            return False
        if running_batch.batch_size() < self.prefill_decode_interval_min_bs:
            self._prefill_decode_interval_remaining = 0
            return False
        self._prefill_decode_interval_remaining -= 1
        return True
"""
        # @@ Run the patched admission rule on a small stand-in for the r5 scheduler.
        ns = {}
        exec(apply_stripe.schedule_patch(source), ns)
        state = SimpleNamespace(
            prefill_decode_interval=3,
            prefill_decode_interval_min_bs=16,
            attn_dp_enabled=False,
        )

        def sample(*sizes):
            state._prefill_decode_interval_remaining = state.prefill_decode_interval
            return [
                ns["defer"](state, SimpleNamespace(batch_size=lambda size=n: size))
                for n in sizes
            ]

        self.assertEqual(sample(15, 16), [False, False])
        self.assertEqual(sample(16, 14, 2, 2), [True, True, True, False])
        self.assertEqual(sample(18, 0, 18), [True, False, False])
        state.attn_dp_enabled = True
        self.assertEqual(sample(17, 15), [True, False])

    def test_pinned_runtime_drift_is_an_error(self):
        for hook in (
            apply_stripe.schedule_patch,
            apply_stripe.pool_patch,
            apply_stripe.dsa_patch,
            apply_stripe.loop_patch,
            apply_stripe.indexer_patch,
            apply_stripe.host_patch,
            apply_stripe.budget_patch,
        ):
            with self.assertRaises(ValueError):
                apply_stripe.transform("unexpected runtime\n", hook)
        patched = apply_stripe.transform("s", lambda s: s + "data")
        self.assertEqual(apply_stripe.transform(patched, self.fail), patched)
