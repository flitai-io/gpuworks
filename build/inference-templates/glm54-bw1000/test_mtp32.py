import io
import json
from pathlib import Path
import tarfile
import tempfile
import textwrap
from types import SimpleNamespace
import unittest
from unittest.mock import Mock, patch

import build
from mtp32 import apply_vision


class MTP32Test(unittest.TestCase):
    def test_packaging_ignores_experiments_and_rejects_missing_sources(self):
        with tempfile.TemporaryDirectory() as directory:
            folder = Path(directory)
            for name in build.MTP32_FILES:
                (folder / name).write_bytes(b"pass\n")
            (folder / "diagnostics.py").write_bytes(b"pass\n")
            self.assertNotIn("diagnostics.py", build._mtp32_files(folder))
            (folder / "apply_stripe.py").unlink()
            with self.assertRaisesRegex(ValueError, "apply_stripe"):
                build._mtp32_files(folder)

    def test_separate_addon(self):
        data = build.build_bytes(mtp32=True)
        self.assertEqual(data, build.build_bytes(mtp32=True))
        self.assertNotEqual(data, build.build_bytes())
        with tarfile.open(fileobj=io.BytesIO(data)) as archive:
            self.assertCountEqual(
                archive.getnames(),
                (
                    "apply_vision.py",
                    "apply_stripe.py",
                    "glm54_hsw_kv.py",
                    "glm54_hsw_layout.py",
                    "glm54_keep_edges.py",
                    "glm54_hsw_stripes.py",
                ),
            )
            for member in archive.getmembers():
                self.assertTrue(member.isfile())
                self.assertEqual(member.name, Path(member.name).name)
                source = archive.extractfile(member).read()
                self.assertNotIn(b"\r", source)
                compile(source, member.name, "exec")

    def test_vision_patch_once_and_fail_closed_on_image_drift(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            loader = root / "utils/hf_transformers/processor.py"
            loader.parent.mkdir(parents=True)
            loader.write_text(
                "def get_processor():\n"
                "    _fix_added_tokens_encoding(tokenizer)\n"
                "    attach_additional_stop_token_ids(tokenizer)\n"
                "    return processor\n",
                encoding="utf-8",
            )
            apply_vision.apply(root)
            once = loader.read_text(encoding="utf-8")
            self.assertEqual(once.count(apply_vision.VISION), 1)
            apply_vision.apply(root)
            self.assertEqual(once, loader.read_text(encoding="utf-8"))
            loader.write_text("def get_processor(): pass\n", encoding="utf-8")
            with self.assertRaisesRegex(RuntimeError, "Unsupported SGLang"):
                apply_vision.apply(root)

    def test_vision_fallback_preserves_selected_backend_and_patch_geometry(self):
        image = dict(
            patch_size=14,
            merge_size=2,
            temporal_patch_size=2,
            image_mean=[0] * 3,
            image_std=[1] * 3,
            do_rescale=True,
            min_image_tokens=16,
            max_image_tokens=2048,
        )
        meta = {"processor_class": "Glm5NextProcessor", "image_processor": image}
        config = SimpleNamespace(model_type="glm_loop", image_token_id=101)
        tokenizer = SimpleNamespace(chat_template="t")
        pil, fast = Mock(), Mock()
        transformers = SimpleNamespace(
            Glm4vImageProcessor=fast,
            Glm4vVideoProcessor=Mock(),
            Glm4vProcessor=Mock(return_value=SimpleNamespace(image_token_id=101)),
        )
        stubs = {
            "transformers": transformers,
            "transformers.models.glm4v.image_processing_pil_glm4v": SimpleNamespace(
                Glm4vImageProcessorPil=pil
            ),
        }
        with tempfile.TemporaryDirectory() as tmp, patch.dict("sys.modules", stubs):
            path = Path(tmp) / "processor_config.json"
            path.write_text(json.dumps(meta), encoding="utf-8")

            def fallback(backend):
                env = dict(
                    Path=Path,
                    config=config,
                    processor=tokenizer,
                    PreTrainedTokenizerBase=SimpleNamespace,
                    tokenizer_name=tmp,
                    tokenizer=tokenizer,
                    image_processor_backend=backend,
                    logger=Mock(),
                )
                # @@ Exercise the exact block injected into the pinned r5 loader.
                exec(textwrap.dedent(apply_vision.VISION), env)
                return env["processor"]

            for backend, ctor in (("pil", pil), ("auto", fast)):
                self.assertEqual(fallback(backend).image_token_id, 101)
                ctor.assert_called_once()
                self.assertEqual(
                    ctor.call_args.kwargs["size"],
                    {"shortest_edge": 12544, "longest_edge": 1605632},
                )
                self.assertIs(
                    transformers.Glm4vProcessor.call_args.kwargs["image_processor"],
                    ctor.return_value,
                )
            config.image_token_id = 102
            with self.assertRaisesRegex(ValueError, "placeholder id"):
                fallback("pil")
            image["patch_size"] = 16
            path.write_text(json.dumps(meta), encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "patch layout"):
                fallback("pil")
