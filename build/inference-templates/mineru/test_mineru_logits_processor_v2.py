import ast
import importlib.util
import io
import math
import os
from pathlib import Path
import tarfile
import tempfile
from types import SimpleNamespace
from unittest import TestCase, main
from unittest.mock import patch

import package

try:
    import torch
except ModuleNotFoundError:
    torch = None

HERE = Path(__file__).resolve().parent
V1_ARCHIVE = package.ASSETS / "mineru-logits.tar.gz"
V2_ARCHIVE = package.ASSETS / "mineru-logits-v2.tar.gz"


def require_torch(case: TestCase):
    if torch is not None:
        return torch
    if os.environ.get("GPUWORKS_TEST_STRICT") == "1":
        case.fail("torch is required when GPUWORKS_TEST_STRICT=1")
    case.skipTest("torch not installed; set GPUWORKS_TEST_STRICT=1 to require it")


def load_processor_from_archive():
    with tarfile.open(V2_ARCHIVE, mode="r:gz") as tar:
        member = tar.extractfile("mineru_logits_processor_v2.py")
        if member is None:
            raise AssertionError("mineru_logits_processor_v2.py missing from archive")
        source = member.read()
    with tempfile.TemporaryDirectory() as staging:
        module_path = Path(staging) / "mineru_logits_processor_v2.py"
        module_path.write_bytes(source)
        spec = importlib.util.spec_from_file_location("mineru_logits_processor_v2", module_path)
        module = importlib.util.module_from_spec(spec)
        interface = "vllm.v1.worker.gpu.sample.logits_processor"
        with patch.dict("sys.modules", {interface: SimpleNamespace(LogitsProcessor=object)}):
            spec.loader.exec_module(module)
        return module.MinerUNoRepeatNGramLogitsProcessor


class MinerUArchiveTest(TestCase):
    def test_committed_archives_match_package_script(self):
        self.assertEqual(package.check_artifacts(), [])

    def test_archive_members_and_deterministic_metadata(self):
        for filename, expected_names in package.ARTIFACTS:
            archive_path = package.ASSETS / filename
            with self.subTest(archive=filename):
                with tarfile.open(archive_path, mode="r:gz") as tar:
                    members = tar.getmembers()
                    self.assertEqual([m.name for m in members], list(expected_names))
                    for member in members:
                        self.assertEqual(member.mode, 0o644)
                        self.assertEqual(member.mtime, 0)
                        self.assertEqual(member.uid, 0)
                        self.assertEqual(member.gid, 0)
                        self.assertEqual(member.uname, "")
                        self.assertEqual(member.gname, "")
                        expected_bytes = (HERE / member.name).read_bytes().replace(b"\r\n", b"\n")
                        self.assertEqual(tar.extractfile(member).read(), expected_bytes)

    def test_packaged_v2_module_parses_and_exposes_processor(self):
        with tarfile.open(V2_ARCHIVE, mode="r:gz") as tar:
            source = tar.extractfile("mineru_logits_processor_v2.py").read().decode("utf-8")
        tree = ast.parse(source)
        classes = {node.name for node in tree.body if isinstance(node, ast.ClassDef)}
        self.assertIn("MinerUNoRepeatNGramLogitsProcessor", classes)


class MinerULogitsProcessorV2Test(TestCase):
    def test_merges_request_slots_and_only_masks_generated_ngrams(self):
        torch_mod = require_torch(self)
        processor_class = load_processor_from_archive()
        states = SimpleNamespace(
            max_num_reqs=3,
            prompt_len=SimpleNamespace(np=[2, 1, 0]),
            all_token_ids=SimpleNamespace(gpu=torch_mod.tensor([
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
        logits = torch_mod.zeros((3, 10))
        logits[2, 6] = -math.inf
        self.assertIs(processor.apply(logits, context), logits)
        self.assertEqual([torch_mod.where(row.isneginf())[0].tolist() for row in logits], [[4, 5], [], [2, 3, 6]])

        # Slot 0 is recycled for a new request with the constraint omitted.
        self.assertFalse(processor.add_request(0, SimpleNamespace(extra_args=None)))
        logits.zero_()
        processor.apply(logits, context)
        self.assertEqual([torch_mod.where(row.isneginf())[0].tolist() for row in logits], [[4, 5], [], []])

    def test_rejects_bool_and_non_positive_ngram_sizes(self):
        torch_mod = require_torch(self)
        processor_class = load_processor_from_archive()
        states = SimpleNamespace(
            max_num_reqs=2,
            prompt_len=SimpleNamespace(np=[0, 0]),
            all_token_ids=SimpleNamespace(gpu=torch_mod.zeros((2, 4), dtype=torch_mod.long)),
        )
        processor = processor_class(SimpleNamespace(speculative_config=None), states)
        for bad in (True, False, 0, -1, -5, None, "invalid", float("inf"), float("nan")):
            with self.subTest(raw=bad):
                self.assertFalse(processor.add_request(0, SimpleNamespace(extra_args={"no_repeat_ngram_size": bad})))
                self.assertEqual(processor.ngram_sizes[0], 0)
        self.assertTrue(processor.add_request(1, SimpleNamespace(extra_args={"no_repeat_ngram_size": 3})))
        self.assertEqual(processor.ngram_sizes[1], 3)

    def test_ignores_out_of_range_token_ids_without_corrupting_logits(self):
        torch_mod = require_torch(self)
        processor_class = load_processor_from_archive()
        states = SimpleNamespace(
            max_num_reqs=2,
            prompt_len=SimpleNamespace(np=[0, 0]),
            all_token_ids=SimpleNamespace(gpu=torch_mod.tensor([
                # 2-gram prefix is [1]; matches precede -1, 10 (out of range) and 4 (valid).
                [1, -1, 1, 10, 1, 4, 1],
                # 1-gram matches every generated token, including negative and >= vocab_size.
                [-5, 99, 7, 0, 0, 0, 0],
            ])),
        )
        processor = processor_class(SimpleNamespace(speculative_config=None), states)
        self.assertTrue(processor.add_request(0, SimpleNamespace(extra_args={"no_repeat_ngram_size": 2})))
        self.assertTrue(processor.add_request(1, SimpleNamespace(extra_args={"no_repeat_ngram_size": 1})))

        context = SimpleNamespace(idx_mapping_np=[0, 1], seq_lens_upper_bound_np=[7, 3])
        logits = torch_mod.zeros((2, 10))
        processor.apply(logits, context)
        # Index 0 and index 9 must remain unmasked despite clamping out-of-range tokens.
        self.assertEqual([torch_mod.where(row.isneginf())[0].tolist() for row in logits], [[4], [7]])

        empty_logits = torch_mod.zeros((2, 0))
        self.assertIs(processor.apply(empty_logits, context), empty_logits)

    def test_rejects_speculative_decoding(self):
        require_torch(self)
        processor_class = load_processor_from_archive()
        states = SimpleNamespace(max_num_reqs=1)
        with self.assertRaises(ValueError):
            processor_class(SimpleNamespace(speculative_config=object()), states)


if __name__ == "__main__":
    main()
