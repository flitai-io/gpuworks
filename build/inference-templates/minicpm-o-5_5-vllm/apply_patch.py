#!/usr/bin/env python3
"""Idempotent runtime patch adding MiniCPMO5_5 support to vLLM 0.21 / 0.34 / 0.35+.

Supports:
  - vLLM 0.34 / 0.35 (NVIDIA, PPU-ZW810E, Ascend 910B with vllm-ascend)
  - vLLM 0.21 (Hygon K100_AI DTK 26.04)
"""
from __future__ import annotations

import importlib.util
import pathlib
import re
import shutil
import subprocess

HERE = pathlib.Path(__file__).resolve().parent
FILES = HERE / "files"

_VIDEO_HELPER = '''
_VIDEO_TO_IMAGE_KWARGS: dict[str, str] = {
    "video_pixel_values": "pixel_values",
    "video_image_sizes": "image_sizes",
    "video_tgt_sizes": "tgt_sizes",
    "video_embeds": "image_embeds",
}

def _image_kwargs_from_video(kwargs: Mapping[str, object]) -> dict[str, object]:
    return {
        _VIDEO_TO_IMAGE_KWARGS[k]: v
        for k, v in kwargs.items()
        if k in _VIDEO_TO_IMAGE_KWARGS
    }
'''


def _find_pkg_root(name: str) -> pathlib.Path | None:
    spec = importlib.util.find_spec(name)
    if spec is None or not spec.submodule_search_locations:
        return None
    return pathlib.Path(list(spec.submodule_search_locations)[0])


def insert_after(path: pathlib.Path, anchor: str, addition: str, sentinel: str) -> None:
    text = path.read_text(encoding="utf-8")
    if sentinel in text:
        return
    if anchor not in text:
        raise RuntimeError(f"Anchor not found in {path}: {anchor!r}")
    path.write_text(text.replace(anchor, anchor + addition, 1), encoding="utf-8")


def replace_once(path: pathlib.Path, old: str, new: str, sentinel: str) -> None:
    text = path.read_text(encoding="utf-8")
    if sentinel in text:
        return
    if old not in text:
        raise RuntimeError(f"Target not found in {path}: {old!r}")
    path.write_text(text.replace(old, new, 1), encoding="utf-8")


def patch_vllm_ascend(ascend_root: pathlib.Path | None = None) -> str:
    root = ascend_root if ascend_root is not None else _find_pkg_root("vllm_ascend")
    if root is None:
        return "not_installed"
    ib = root / "worker" / "v2" / "input_batch.py"
    if not ib.is_file():
        return "no_v2_input_batch"
    text = ib.read_text(encoding="utf-8")
    if "**extra_kwargs" in text:
        return "already_patched"
    pattern = r"(def make_dummy\([^\)]*?)(\)\s*(?:->[^:]+)?\s*:)"
    m = re.search(pattern, text, flags=re.S)
    if not m:
        return "no_make_dummy"
    head, tail = m.group(1), m.group(2)
    sep = "" if head.rstrip().endswith((",", "(")) else ", "
    patched = text[: m.start()] + head + sep + "**extra_kwargs" + tail + text[m.end() :]
    ib.write_text(patched, encoding="utf-8")
    return "patched"


def patch_vllm_021(vllm: pathlib.Path, tf: pathlib.Path) -> None:
    """Apply MiniCPMO5_5 backport for vLLM 0.21 (e.g., Hygon DTK 26.04)."""
    # 1. Compatibility shims
    mm_cfg = vllm / "config" / "multimodal.py"
    mm_t = mm_cfg.read_text(encoding="utf-8")
    if "MultiModalDummyOptions =" not in mm_t and "class MultiModalDummyOptions(" not in mm_t and "class MultiModalDummyOptions:" not in mm_t:
        mm_cfg.write_text(mm_t + "\nMultiModalDummyOptions = BaseDummyOptions\n", encoding="utf-8")

    for sub in (
        vllm / "multimodal" / "processing" / "__init__.py",
        vllm / "multimodal" / "processing" / "processor.py",
    ):
        if sub.is_file():
            t = sub.read_text(encoding="utf-8")
            if "def cached_encode" not in t:
                sub.write_text(
                    t
                    + "\ndef cached_encode(tokenizer, text, add_special_tokens=False):\n"
                    + "    return tokenizer.encode(text, add_special_tokens=add_special_tokens)\n",
                    encoding="utf-8",
                )

    tu = vllm / "utils" / "torch_utils.py"
    if tu.is_file():
        tu_t = tu.read_text(encoding="utf-8")
        if "def token_ids_to_tensor" not in tu_t:
            tu.write_text(
                tu_t
                + "\ndef token_ids_to_tensor(token_ids, device=None):\n"
                + "    import torch\n"
                + "    return torch.tensor(token_ids, dtype=torch.long, device=device)\n",
                encoding="utf-8",
            )

    gsd = vllm / "utils" / "gpu_sync_debug.py"
    if not gsd.exists():
        gsd.write_text(
            "import contextlib\n"
            "def gpu_sync_allowed(*args, **kwargs):\n"
            "    return contextlib.nullcontext()\n",
            encoding="utf-8",
        )

    cache_p = vllm / "utils" / "cache.py"
    if cache_p.is_file():
        ct = cache_p.read_text(encoding="utf-8")
        old_pop = (
            "        if key not in self:\n"
            "            return default\n"
        )
        new_pop = (
            "        if key not in self:\n"
            "            self._LRUCache__order.pop(key, None)\n"
            "            return default\n"
        )
        if "self._LRUCache__order.pop(key, None)" not in ct and old_pop in ct:
            ct = ct.replace(old_pop, new_pop, 1)
        old_clear = (
            "        while len(self) > 0:\n"
            "            self.remove_oldest(remove_pinned=True)\n"
        )
        new_clear = (
            "        while len(self) > 0:\n"
            "            self.remove_oldest(remove_pinned=True)\n"
            "        self._LRUCache__order.clear()\n"
        )
        if "self._LRUCache__order.clear()" not in ct and old_clear in ct:
            ct = ct.replace(old_clear, new_clear, 1)
        cache_p.write_text(ct, encoding="utf-8")

    # 2. Inject transformers minicpmv4_6 / minicpmv4_7 if absent
    dst_tf46 = tf / "models" / "minicpmv4_6"
    if not (dst_tf46 / "image_processing_minicpmv4_6.py").exists():
        dst_tf46.mkdir(parents=True, exist_ok=True)
        shutil.copy2(FILES / "image_processing_minicpmv4_6.py", dst_tf46 / "image_processing_minicpmv4_6.py")
        (dst_tf46 / "__init__.py").write_text(
            "from .image_processing_minicpmv4_6 import MiniCPMV4_6ImageProcessor\n",
            encoding="utf-8",
        )
    dst_tf47 = tf / "models" / "minicpmv4_7"
    if not dst_tf47.exists():
        shutil.copytree(FILES / "minicpmv4_7", dst_tf47)

    # 3. Patch native vLLM 0.21 utils.py (_load_param shard_id), minicpmv.py & minicpmo.py in place
    models_dir = vllm / "model_executor" / "models"
    utils_p = models_dir / "utils.py"
    if utils_p.is_file():
        ut = utils_p.read_text(encoding="utf-8")
        old_call = (
            '            weight_loader = getattr(param, "weight_loader", default_weight_loader)\n'
            "            weight_loader(param, weight_data)\n"
        )
        new_call = (
            '            weight_loader = getattr(param, "weight_loader", default_weight_loader)\n'
            '            shard_id = getattr(weight_data, "shard_id", None)\n'
            "            if shard_id is not None:\n"
            "                weight_loader(param, weight_data, shard_id)\n"
            "            else:\n"
            "                weight_loader(param, weight_data)\n"
        )
        if 'getattr(weight_data, "shard_id", None)' not in ut and old_call in ut:
            utils_p.write_text(ut.replace(old_call, new_call, 1), encoding="utf-8")

    mv_p = models_dir / "minicpmv.py"
    mv_t = mv_p.read_text(encoding="utf-8")
    if "def _image_kwargs_from_video" not in mv_t:
        mv_p.write_text(mv_t + "\n" + _VIDEO_HELPER + "\n", encoding="utf-8")

    mo_p = models_dir / "minicpmo.py"
    mo_t = mo_p.read_text(encoding="utf-8")
    if "class MiniCPMOAudioMixin" not in mo_t:
        mo_t = mo_t.replace(
            "class MiniCPMOBaseModel:",
            "class MiniCPMOAudioMixin:\n"
            "    def init_audio_module(self, *, vllm_config: VllmConfig, prefix: str = \"\"):\n"
            "        return MiniCPMOBaseModel.init_audio_module(self, vllm_config=vllm_config, prefix=prefix)\n"
            "    def subsequent_chunk_mask(self, *a, **kw): return MiniCPMOBaseModel.subsequent_chunk_mask(self, *a, **kw)\n"
            "    def _get_feat_extract_output_lengths(self, *a, **kw): return MiniCPMOBaseModel._get_feat_extract_output_lengths(self, *a, **kw)\n"
            "    def get_audio_hidden_states(self, *a, **kw): return MiniCPMOBaseModel.get_audio_hidden_states(self, *a, **kw)\n"
            "    def _parse_and_validate_audio_input(self, *a, **kw): return MiniCPMOBaseModel._parse_and_validate_audio_input(self, *a, **kw)\n"
            "    def _process_audio_input(self, *a, **kw): return MiniCPMOBaseModel._process_audio_input(self, *a, **kw)\n\n"
            "class MiniCPMOBaseModel:",
            1,
        )
    if "def get_audio_chunk_input" not in mo_t:
        mo_t = mo_t.replace(
            "    def get_audio_placeholder(",
            "    def get_audio_chunk_input(self, mm_kwargs: Mapping[str, object]) -> bool:\n"
            "        return bool(mm_kwargs.get(\"chunk_input\", self.get_model_version() < (4, 5)))\n\n"
            "    def get_audio_placeholder(",
            1,
        ).replace(
            "mm_kwargs={**mm_kwargs, \"chunk_input\": True},",
            "mm_kwargs={**mm_kwargs, \"chunk_input\": self.info.get_audio_chunk_input(mm_kwargs)},",
        )
    mo_p.write_text(mo_t, encoding="utf-8")

    # 4. Install minicpmv4_6.py, minicpmv4_7.py, minicpmo5_5.py
    m46 = (FILES / "minicpmv4_6.py").read_text(encoding="utf-8")
    m46 = m46.replace(
        "from transformers import MiniCPMV4_6Config",
        "from transformers import PretrainedConfig as MiniCPMV4_6Config",
    ).replace(
        "from transformers import MiniCPMV4_6ImageProcessor",
        "from transformers.models.minicpmv4_6.image_processing_minicpmv4_6 import MiniCPMV4_6ImageProcessor",
    )
    m46 = re.sub(r"\s*orig_to_new_stacked=\{[^}]*\},", "", m46)
    m46 = m46.replace(
        "    def process_images(\n"
        "        self,\n"
        "        mm_data: Mapping[str, object],\n"
        "        mm_kwargs: Mapping[str, object],\n"
        "    ) -> Mapping[str, NestedTensors]:",
        "    def process_images(\n"
        "        self,\n"
        "        mm_data: Mapping[str, object],\n"
        "        mm_kwargs: Mapping[str, object],\n"
        "        tok_kwargs: Mapping[str, object] | None = None,\n"
        "    ) -> Mapping[str, NestedTensors]:",
    ).replace(
        "    def process_videos(\n"
        "        self,\n"
        "        mm_data: Mapping[str, object],\n"
        "        mm_kwargs: Mapping[str, object],\n"
        "    ) -> Mapping[str, NestedTensors]:",
        "    def process_videos(\n"
        "        self,\n"
        "        mm_data: Mapping[str, object],\n"
        "        mm_kwargs: Mapping[str, object],\n"
        "        tok_kwargs: Mapping[str, object] | None = None,\n"
        "    ) -> Mapping[str, NestedTensors]:",
    )
    if "text_model = Qwen3_5MoeForCausalLM" not in m46:
        m46 = m46.replace(
            "from .qwen3_5 import Qwen3_5ForCausalLM\n",
            "from .qwen3_5 import Qwen3_5ForCausalLM, Qwen3_5MoeForCausalLM\n",
        ).replace(
            '            config.model_type = "qwen3_5_text"\n'
            '            try:\n'
            '                self.language_model = Qwen3_5ForCausalLM(\n',
            '            is_moe = (vllm_config.model_config.hf_text_config.model_type == "qwen3_5_moe_text")\n'
            '            text_model = Qwen3_5MoeForCausalLM if is_moe else Qwen3_5ForCausalLM\n'
            '            config.model_type = "qwen3_5_moe_text" if is_moe else "qwen3_5_text"\n'
            '            try:\n'
            '                self.language_model = text_model(\n',
        )
    (models_dir / "minicpmv4_6.py").write_text(m46, encoding="utf-8")
    shutil.copy2(FILES / "minicpmv4_7.py", models_dir / "minicpmv4_7.py")

    m55 = (FILES / "minicpmo5_5.py").read_text(encoding="utf-8")
    m55 = m55.replace(
        "from transformers import MiniCPMV4_6ImageProcessor",
        "from transformers.models.minicpmv4_6.image_processing_minicpmv4_6 import MiniCPMV4_6ImageProcessor",
    ).replace(
        "**super().get_mm_max_tokens_per_item(seq_len, mm_counts),",
        '**(super().get_mm_max_tokens_per_item(seq_len, mm_counts) or {"image": 2048, "video": 16384}),',
    ).replace(
        "    def get_image_processor(self, **kwargs: object):\n"
        "        return self._image_processor\n",
        "    def get_image_processor(self, **kwargs: object):\n"
        "        return self._image_processor\n\n"
        "    def _merge_and_resolve_mm_processor_kwargs(self, mm_kwargs: Mapping[str, object]) -> dict[str, object]:\n"
        "        base = {}\n"
        "        mc = getattr(self.ctx, 'model_config', None)\n"
        "        mmc = getattr(mc, 'multimodal_config', None) if mc is not None else None\n"
        "        if mmc is not None and getattr(mmc, 'mm_processor_kwargs', None):\n"
        "            base.update(mmc.mm_processor_kwargs)\n"
        "        if mm_kwargs:\n"
        "            base.update(mm_kwargs)\n"
        "        supported = self.get_supported_mm_processor_kwargs()\n"
        "        out: dict[str, object] = {scope: dict(base.get(scope, {})) if isinstance(base.get(scope), Mapping) else {} for scope in supported}\n"
        "        for k, v in base.items():\n"
        "            if k in supported:\n"
        "                continue\n"
        "            for scope, keys in supported.items():\n"
        "                if k in keys and k not in out[scope]:\n"
        "                    out[scope][k] = v\n"
        "        return out\n",
    ).replace(
        "    def _get_mm_fields_config(\n",
        "    def _recompute_cached_prompt_update(self, cached_update, new_item_idx):\n"
        "        from dataclasses import replace\n"
        "        return replace(cached_update, item_idx=new_item_idx)\n\n"
        "    def _get_mm_fields_config(\n",
    )
    (models_dir / "minicpmo5_5.py").write_text(m55, encoding="utf-8")

    # 5. Registry, arch convertor, model config
    insert_after(
        models_dir / "registry.py",
        '    "MiniCPMO": ("minicpmo", "MiniCPMO"),\n',
        '    "MiniCPMO5_5": ("minicpmo5_5", "MiniCPMO5_5"),\n',
        '"MiniCPMO5_5":',
    )

    conv = vllm / "transformers_utils" / "model_arch_config_convertor.py"
    t = conv.read_text(encoding="utf-8")
    if "class MiniCPMOModelArchConfigConvertor" not in t:
        cls_code = (
            "\n\nclass MiniCPMOModelArchConfigConvertor(ModelArchConfigConvertorBase):\n"
            "    def __init__(self, hf_config, hf_text_config, revision=None):\n"
            "        super().__init__(hf_config, hf_text_config)\n"
            '        if self.get_architectures() == ["MiniCPMO"] and getattr(hf_config, "text_model_type", None) == "qwen3_5_moe_text":\n'
            '            hf_config.architectures = ["MiniCPMO5_5"]\n\n'
        )
        idx = t.find("MODEL_ARCH_CONFIG_CONVERTOR")
        if idx == -1:
            raise RuntimeError("MODEL_ARCH_CONFIG_CONVERTOR not found")
        t = t[:idx] + cls_code + t[idx:]
        for anchor in ('"minicpm":', '"qwen3_5":', '"deepseek_v3":', "{"):
            pos = t.find(anchor, idx + len(cls_code))
            if pos != -1:
                nl = t.find("\n", pos) + 1
                t = t[:nl] + '    "minicpmo": MiniCPMOModelArchConfigConvertor,\n' + t[nl:]
                break
        conv.write_text(t, encoding="utf-8")

    mcfg = models_dir / "config.py"
    t = mcfg.read_text(encoding="utf-8")
    if "class MiniCPMO5_5Config" not in t:
        cls_code = (
            "\nclass MiniCPMO5_5Config(VerifyAndUpdateConfig):\n"
            "    @staticmethod\n"
            "    def verify_and_update_model_config(model_config) -> None:\n"
            "        if model_config.multimodal_config is not None:\n"
            "            model_config.multimodal_config.interleave_mm_strings = True\n\n"
        )
        idx = t.find("MODELS_CONFIG_MAP")
        if idx == -1:
            raise RuntimeError("MODELS_CONFIG_MAP not found")
        t = t[:idx] + cls_code + t[idx:]
        brace = t.find("{", idx + len(cls_code)) + 1
        t = t[:brace] + '\n    "MiniCPMO5_5": MiniCPMO5_5Config,' + t[brace:]
        mcfg.write_text(t, encoding="utf-8")


def patch_vllm_modern(vllm: pathlib.Path) -> None:
    """Apply MiniCPMO5_5 PR #76852 patch for vLLM 0.34 / 0.35+."""
    models_dir = vllm / "model_executor" / "models"
    dst_model = models_dir / "minicpmo5_5.py"
    if not dst_model.exists():
        dst_model.write_text((FILES / "minicpmo5_5.py").read_text(encoding="utf-8"), encoding="utf-8")

    dst_renderer = vllm / "renderers" / "minicpmo5_5.py"
    if not dst_renderer.exists():
        dst_renderer.write_text((FILES / "renderer_minicpmo5_5.py").read_text(encoding="utf-8"), encoding="utf-8")

    cfg_model = vllm / "config" / "model.py"
    insert_after(cfg_model, '    "mistral",\n', '    "minicpmo5_5",\n', '"minicpmo5_5"')
    insert_after(
        cfg_model,
        '            elif arch == "DeepseekV32ForCausalLM":\n                self.tokenizer_mode = "deepseek_v32"\n',
        '            elif arch == "MiniCPMO5_5":\n                self.tokenizer_mode = "minicpmo5_5"\n',
        'elif arch == "MiniCPMO5_5":',
    )

    mcfg = models_dir / "config.py"
    if "class MiniCPMO5_5Config" not in mcfg.read_text(encoding="utf-8"):
        cls_code = (
            "class MiniCPMO5_5Config(VerifyAndUpdateConfig):\n"
            "    @staticmethod\n"
            '    def verify_and_update_model_config(model_config: "ModelConfig") -> None:\n'
            "        if model_config.multimodal_config is not None:\n"
            "            model_config.multimodal_config.interleave_mm_strings = True\n\n\n"
        )
        text = mcfg.read_text(encoding="utf-8")
        idx = text.find("MODELS_CONFIG_MAP")
        if idx == -1:
            raise RuntimeError("MODELS_CONFIG_MAP not found")
        mcfg.write_text(text[:idx] + cls_code + text[idx:], encoding="utf-8")
    insert_after(
        mcfg,
        '    "LlamaNemotronVLModel": LlamaNemotronVLConfig,\n',
        '    "MiniCPMO5_5": MiniCPMO5_5Config,\n',
        '"MiniCPMO5_5": MiniCPMO5_5Config',
    )

    minicpmo_py = models_dir / "minicpmo.py"
    if "def get_audio_chunk_input" not in minicpmo_py.read_text(encoding="utf-8"):
        res = subprocess.run(
            ["patch", "-p1", "--forward"],
            cwd=str(vllm.parent),
            input=(FILES / "minicpmo.patch").read_text(encoding="utf-8"),
            text=True,
            capture_output=True,
        )
        if res.returncode != 0:
            raise RuntimeError(f"patch minicpmo.py failed:\n{res.stdout}\n{res.stderr}")

    v46 = models_dir / "minicpmv4_6.py"
    if "Qwen3_5MoeForCausalLM" not in v46.read_text(encoding="utf-8"):
        replace_once(
            v46,
            "from .qwen3_5 import Qwen3_5ForCausalLM\n",
            "from .qwen3_5 import Qwen3_5ForCausalLM, Qwen3_5MoeForCausalLM\n",
            "Qwen3_5MoeForCausalLM",
        )
        replace_once(
            v46,
            '            config.model_type = "qwen3_5_text"\n'
            "            try:\n"
            "                self.language_model = Qwen3_5ForCausalLM(\n",
            "            is_moe = (\n"
            '                vllm_config.model_config.hf_text_config.model_type == "qwen3_5_moe_text"\n'
            "            )\n"
            "            text_model = Qwen3_5MoeForCausalLM if is_moe else Qwen3_5ForCausalLM\n"
            '            config.model_type = "qwen3_5_moe_text" if is_moe else "qwen3_5_text"\n'
            "            try:\n"
            "                self.language_model = text_model(\n",
            "text_model = Qwen3_5MoeForCausalLM",
        )
    if "class MiniCPMV4_6MultiModalProcessor(MiniCPMVMultiModalProcessor):" in v46.read_text(encoding="utf-8"):
        replace_once(v46, "from .minicpmv import (\n", "from .minicpmv import (\n    _I,\n", "    _I,\n")
        replace_once(
            v46,
            "class MiniCPMV4_6MultiModalProcessor(MiniCPMVMultiModalProcessor):",
            "class MiniCPMV4_6MultiModalProcessor(MiniCPMVMultiModalProcessor[_I]):",
            "MiniCPMVMultiModalProcessor[_I]",
        )

    v47 = models_dir / "minicpmv4_7.py"
    replace_once(
        v47,
        "from .minicpmv import MiniCPMVDummyInputsBuilder\n",
        "from .minicpmv import _I, MiniCPMVDummyInputsBuilder\n",
        "from .minicpmv import _I,",
    )
    replace_once(
        v47,
        "class MiniCPMV4_7MultiModalProcessor(MiniCPMV4_6MultiModalProcessor):",
        "class MiniCPMV4_7MultiModalProcessor(MiniCPMV4_6MultiModalProcessor[_I]):",
        "MiniCPMV4_6MultiModalProcessor[_I]",
    )
    replace_once(
        v47,
        "            or not mm_features\n",
        '            or not any(f.modality in ("image", "video") for f in mm_features)\n',
        'f.modality in ("image", "video")',
    )
    v47_txt = v47.read_text(encoding="utf-8")
    if "while ge < s_end and ids_flat[ge].item() in gap_ok_ids:" in v47_txt:
        replace_once(
            v47,
            "while ge < s_end and ids_flat[ge].item() in gap_ok_ids:",
            "while ge < s_end and ids_flat[ge].item() in structural_ids:",
            "ids_flat[ge].item() in structural_ids:",
        )

    insert_after(
        models_dir / "registry.py",
        '    "MiniCPMO": ("minicpmo", "MiniCPMO"),\n',
        '    "MiniCPMO5_5": ("minicpmo5_5", "MiniCPMO5_5"),\n',
        '"MiniCPMO5_5":',
    )
    insert_after(
        vllm / "renderers" / "registry.py",
        '    "mistral": ("mistral", "MistralRenderer"),\n',
        '    "minicpmo5_5": ("minicpmo5_5", "MiniCPMO5_5Renderer"),\n',
        '"minicpmo5_5":',
    )
    insert_after(
        vllm / "tokenizers" / "registry.py",
        '    "mistral": ("mistral", "MistralTokenizer"),\n',
        '    "minicpmo5_5": ("hf", "CachedHfTokenizer"),\n',
        '"minicpmo5_5":',
    )

    conv = vllm / "transformers_utils" / "model_arch_config_convertor.py"
    if "class MiniCPMOModelArchConfigConvertor" not in conv.read_text(encoding="utf-8"):
        text = conv.read_text(encoding="utf-8")
        cls_code = (
            "\n\nclass MiniCPMOModelArchConfigConvertor(ModelArchConfigConvertorBase):\n"
            "    def __init__(\n"
            "        self,\n"
            "        hf_config: PreTrainedConfig,\n"
            "        hf_text_config: PreTrainedConfig,\n"
            "        revision: str | None = None,\n"
            "    ):\n"
            "        super().__init__(hf_config, hf_text_config, revision)\n"
            "        if (\n"
            '            self.get_architectures() == ["MiniCPMO"]\n'
            '            and getattr(hf_config, "text_model_type", None) == "qwen3_5_moe_text"\n'
            "        ):\n"
            '            hf_config.architectures = ["MiniCPMO5_5"]\n'
        )
        idx = text.find("MODEL_ARCH_CONFIG_CONVERTORS")
        if idx == -1:
            raise RuntimeError("MODEL_ARCH_CONFIG_CONVERTORS not found")
        conv.write_text(text[:idx] + cls_code + "\n\n" + text[idx:], encoding="utf-8")
    insert_after(
        conv,
        '    "moss_audio": MossAudioModelArchConfigConvertor,\n',
        '    "minicpmo": MiniCPMOModelArchConfigConvertor,\n',
        '"minicpmo": MiniCPMOModelArchConfigConvertor',
    )


def main() -> None:
    vllm = _find_pkg_root("vllm")
    if vllm is None:
        raise RuntimeError("vllm package not found")
    models_dir = vllm / "model_executor" / "models"
    if (models_dir / "minicpmv4_7.py").exists():
        patch_vllm_modern(vllm)
        ascend_status = patch_vllm_ascend()
        print(f"[minicpmo55-vllm] modern patch applied (vllm_ascend={ascend_status})", flush=True)
    else:
        tf = _find_pkg_root("transformers")
        if tf is None:
            raise RuntimeError("transformers package not found")
        patch_vllm_021(vllm, tf)
        print("[minicpmo55-vllm] vLLM 0.21 backport applied", flush=True)


if __name__ == "__main__":
    main()
