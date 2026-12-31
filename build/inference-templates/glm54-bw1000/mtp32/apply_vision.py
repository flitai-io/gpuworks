"""GLM Loop fallback when the checkpoint's Glm5NextProcessor is not registered."""

import importlib.util
from pathlib import Path

VISION = """
    if config.model_type == "glm_loop" and isinstance(processor, PreTrainedTokenizerBase):
        import json
        from transformers import Glm4vProcessor, Glm4vVideoProcessor

        # The stock loader already selected a backend, but it had no image
        # processor to configure. Honor that choice for the fallback too.
        if image_processor_backend == "pil":
            from transformers.models.glm4v.image_processing_pil_glm4v import Glm4vImageProcessorPil as ImageProcessor
        else:
            from transformers import Glm4vImageProcessor as ImageProcessor

        # The W4A8 snapshot names Glm5NextProcessor. Transformers in r5 silently
        # returns the tokenizer alone, losing pixels despite valid media ids.
        source = Path(tokenizer_name) / "processor_config.json"
        settings = json.loads(source.read_text(encoding="utf-8"))
        image = settings["image_processor"]
        if settings.get("processor_class") != "Glm5NextProcessor":
            raise ValueError("Expected GLM-5.4 vision processor metadata")
        patch = image["patch_size"]
        merge = image["merge_size"]
        if (patch, merge, image["temporal_patch_size"], image.get("patch_expand_factor", 1)) != (14, 2, 2, 1):
            raise ValueError("Unexpected GLM-5.4 image patch layout")
        pixels = (patch * merge) ** 2
        image_processor = ImageProcessor(
            image_mean=image["image_mean"], image_std=image["image_std"],
            do_rescale=image["do_rescale"], patch_size=patch, merge_size=merge,
            temporal_patch_size=image["temporal_patch_size"],
            size={"shortest_edge": image["min_image_tokens"] * pixels,
                  "longest_edge": image["max_image_tokens"] * pixels},
        )
        processor = Glm4vProcessor(
            image_processor=image_processor, tokenizer=tokenizer,
            video_processor=Glm4vVideoProcessor(), chat_template=tokenizer.chat_template,
        )
        if processor.image_token_id != config.image_token_id:
            raise ValueError("GLM-5.4 image placeholder id mismatch")
        logger.info("GLM-5.4 image processor activated for the BW1000 W4A8 checkpoint")
"""


def apply(root):
    module = root / "utils/hf_transformers/processor.py"
    source = module.read_text(encoding="utf-8")
    marker = "    _fix_added_tokens_encoding(tokenizer)\n    attach_additional_stop_token_ids(tokenizer)\n"
    if VISION not in source:
        if source.count(marker) != 1:
            raise RuntimeError("Unsupported SGLang processor loader")
        updated = source.replace(marker, marker + VISION)
        compile(updated, str(module), "exec")
        module.write_text(updated, encoding="utf-8")


if __name__ == "__main__":
    spec = importlib.util.find_spec("sglang")
    apply(Path(spec.origin).parent / "srt")
