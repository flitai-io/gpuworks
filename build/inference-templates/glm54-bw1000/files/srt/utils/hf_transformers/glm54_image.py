"""Recover GLM-5.4 pixel processing when the pinned r5 loader returns a tokenizer."""

import json
from pathlib import Path


def build_glm54_processor(model_dir, tokenizer, image_token_id, backend):
    """Use the checkpoint's patch grid, token budget and normalization in GLM-4V."""
    cfg_path = Path(model_dir) / "processor_config.json"
    settings = json.loads(cfg_path.read_text(encoding="utf-8"))
    if settings.get("processor_class") != "Glm5NextProcessor":
        raise ValueError(f"Unexpected GLM-5.4 processor class in {cfg_path}")
    image = settings["image_processor"]
    patch, merge = image["patch_size"], image["merge_size"]
    temporal = image["temporal_patch_size"]
    if (patch, merge, temporal, image.get("patch_expand_factor", 1)) != (14, 2, 2, 1):
        raise ValueError(f"Unsupported GLM-5.4 image patch layout in {cfg_path}")
    lower, upper = image["min_image_tokens"], image["max_image_tokens"]
    if not 0 < lower <= upper:
        raise ValueError(f"Invalid GLM-5.4 image token budget in {cfg_path}")

    from transformers import Glm4vProcessor, Glm4vVideoProcessor

    if backend == "pil":
        from transformers.models.glm4v.image_processing_pil_glm4v import (
            Glm4vImageProcessorPil as ImageProcessor,
        )
    else:
        from transformers import Glm4vImageProcessor as ImageProcessor

    # The checkpoint budgets merged tokens. GLM-4V expects a pixel-area range.
    pixels_per_token = (patch * merge) ** 2
    processor = Glm4vProcessor(
        image_processor=ImageProcessor(
            image_mean=image["image_mean"],
            image_std=image["image_std"],
            do_rescale=image["do_rescale"],
            patch_size=patch,
            merge_size=merge,
            temporal_patch_size=temporal,
            size={
                "shortest_edge": lower * pixels_per_token,
                "longest_edge": upper * pixels_per_token,
            },
        ),
        tokenizer=tokenizer,
        video_processor=Glm4vVideoProcessor(),
        chat_template=tokenizer.chat_template,
    )
    if processor.image_token_id != image_token_id:
        raise ValueError("GLM-5.4 image placeholder id mismatch")
    return processor
