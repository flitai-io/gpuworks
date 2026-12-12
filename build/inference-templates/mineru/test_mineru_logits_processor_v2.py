import importlib.util
import math
from pathlib import Path
from types import SimpleNamespace
from unittest import TestCase, main
from unittest.mock import patch

import torch


def load_processor():
    path = Path(__file__).with_name("mineru_logits_processor_v2.py")
    spec = importlib.util.spec_from_file_location("mineru_logits_processor_v2", path)
    module = importlib.util.module_from_spec(spec)
    interface = "vllm.v1.worker.gpu.sample.logits_processor"
    with patch.dict("sys.modules", {interface: SimpleNamespace(LogitsProcessor=object)}):
        spec.loader.exec_module(module)
    return module.MinerUNoRepeatNGramLogitsProcessor


class MinerULogitsProcessorV2Test(TestCase):
    def test_merges_request_slots_and_only_masks_generated_ngrams(self):
        processor_class = load_processor()
        states = SimpleNamespace(
            max_num_reqs=3,
            prompt_len=SimpleNamespace(np=[2, 1, 0]),
            all_token_ids=SimpleNamespace(gpu=torch.tensor([
                [1, 9, 1, 2, 1, 3, 1, 9],
                [8, 4, 5, 4, 2, 0, 0, 0],
                [3, 5, 3, 0, 0, 0, 0, 0],
            ])),
        )
        processor = processor_class(SimpleNamespace(speculative_config=None), states)
        self.assertTrue(processor.add_request(0, SimpleNamespace(extra_args={"no_repeat_ngram_size": "2"})))
        self.assertTrue(processor.add_request(1, SimpleNamespace(extra_args={"no_repeat_ngram_size": 1})))
        self.assertFalse(processor.add_request(2, SimpleNamespace(extra_args={"no_repeat_ngram_size": "invalid"})))

        # Logit rows are ordered by the current batch, independently of slot order.
        context = SimpleNamespace(idx_mapping_np=[1, 2, 0], seq_lens_upper_bound_np=[4, 3, 7])
        logits = torch.zeros((3, 10))
        logits[2, 6] = -math.inf
        self.assertIs(processor.apply(logits, context), logits)
        self.assertEqual([torch.where(row.isneginf())[0].tolist() for row in logits], [[4, 5], [], [2, 3, 6]])

        # Slot 0 is recycled for a new request with the constraint omitted.
        self.assertFalse(processor.add_request(0, SimpleNamespace(extra_args=None)))
        logits.zero_()
        processor.apply(logits, context)
        self.assertEqual([torch.where(row.isneginf())[0].tolist() for row in logits], [[4, 5], [], []])


if __name__ == "__main__":
    main()
