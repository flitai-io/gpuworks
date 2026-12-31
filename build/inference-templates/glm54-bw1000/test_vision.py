"""Regression tests for the GLM-5.4 tokenizer-only fallback on the r5 runner."""

import json
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import apply_patch  # noqa: E402
from files.srt.utils.hf_transformers.glm54_image import build_glm54_processor  # noqa: E402


class Glm54VisionTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.loader = self.root / "utils/hf_transformers/processor.py"
        self.loader.parent.mkdir(parents=True)
        self.anchor = (
            "    _fix_added_tokens_encoding(tokenizer)\n"
            "    attach_additional_stop_token_ids(tokenizer)\n"
        )
        self.processor_config = {
            "processor_class": "Glm5NextProcessor",
            "image_processor": {
                "image_mean": [0.4, 0.5, 0.6],
                "image_std": [0.2] * 3,
                "do_rescale": True,
                "patch_size": 14, "merge_size": 2, "temporal_patch_size": 2,
                "min_image_tokens": 16, "max_image_tokens": 8000,
            },
        }
        self.tokenizer = SimpleNamespace(chat_template="test template")

    def write_config(self):
        (self.root / "processor_config.json").write_text(
            json.dumps(self.processor_config), encoding="utf-8"
        )

    def test_loader_preserves_native_processors_and_other_models(self):
        self.loader.write_text(
            "def load(processor, config):\n" + self.anchor + "    return processor\n",
            encoding="utf-8",
        )
        apply_patch.patch_vision_loader(self.root)
        installed = self.loader.read_text(encoding="utf-8")
        apply_patch.patch_vision_loader(self.root)
        self.assertEqual(installed, self.loader.read_text(encoding="utf-8"))
        factory = Mock()
        env = dict(
            PreTrainedTokenizerBase=SimpleNamespace, tokenizer=self.tokenizer,
            tokenizer_name=self.root, logger=Mock(), image_processor_backend="pil",
            _fix_added_tokens_encoding=Mock(), attach_additional_stop_token_ids=Mock(),
        )
        modules = {
            "sglang.srt.utils.hf_transformers.glm54_image": SimpleNamespace(
                build_glm54_processor=factory
            )
        }
        # @@ Run the injected code against a synthetic pinned loader.
        with patch.dict(sys.modules, modules):
            exec(installed, env)
            load = env["load"]
            other = SimpleNamespace(model_type="other")
            cfg = SimpleNamespace(model_type="glm_loop", image_token_id=101)
            native = object()
            self.assertIs(load(native, cfg), native)
            self.assertIs(load(self.tokenizer, other), self.tokenizer)
            factory.assert_not_called()
            self.assertIs(load(self.tokenizer, cfg), factory.return_value)
            factory.assert_called_once_with(self.root, self.tokenizer, 101, "pil")

    def test_incompatible_loader_left_intact(self):
        for source, failure in (
            ("def load(): pass\n", RuntimeError),
            ("def load():\n" + self.anchor * 2, RuntimeError),
            ("def load():\n" + self.anchor + "# build_glm54_processor", RuntimeError),
            ("def load(:\n" + self.anchor, SyntaxError),
        ):
            with self.subTest(source=source):
                self.loader.write_text(source, encoding="utf-8")
                with self.assertRaises(failure):
                    apply_patch.patch_vision_loader(self.root)
                self.assertEqual(self.loader.read_text(encoding="utf-8"), source)

    def test_geometry_and_placeholder(self):
        self.write_config()
        pil, fast, processor = Mock(), Mock(), Mock()
        processor.return_value.image_token_id = 101
        stubs = {
            "transformers": SimpleNamespace(
                Glm4vProcessor=processor, Glm4vImageProcessor=fast, Glm4vVideoProcessor=Mock()
            ),
            "transformers.models.glm4v.image_processing_pil_glm4v": SimpleNamespace(
                Glm4vImageProcessorPil=pil
            ),
        }
        with patch.dict(sys.modules, stubs):
            for backend, constructor in (("pil", pil), ("torchvision", fast)):
                result = build_glm54_processor(self.root, self.tokenizer, 101, backend)
                self.assertIs(result, processor.return_value)
                constructor.assert_called_once()
                args = constructor.call_args.kwargs
                self.assertEqual(args["size"], {"shortest_edge": 12544, "longest_edge": 6272000})
                self.assertEqual(args["image_mean"], self.processor_config["image_processor"]["image_mean"])
                self.assertIs(processor.call_args.kwargs["tokenizer"], self.tokenizer)
                self.assertIs(processor.call_args.kwargs["image_processor"], constructor.return_value)
            with self.assertRaisesRegex(ValueError, "placeholder"):
                build_glm54_processor(self.root, self.tokenizer, 100, "pil")

    def test_invalid_metadata(self):
        for key, bad, message in (
            ("processor_class", "Unknown", "processor class"),
            ("temporal_patch_size", 1, "layout"),
            ("max_image_tokens", 8, "token budget"),
        ):
            settings = self.processor_config if key == "processor_class" else self.processor_config["image_processor"]
            with self.subTest(key=key), patch.dict(settings, {key: bad}):
                self.write_config()
                with self.assertRaisesRegex(ValueError, message):
                    build_glm54_processor(self.root, self.tokenizer, 101, "pil")


if __name__ == "__main__":
    unittest.main()
