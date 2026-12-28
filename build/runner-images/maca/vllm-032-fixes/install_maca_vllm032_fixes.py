#!/usr/bin/env python3
"""Idempotent, strict installer for MetaX MACA 3.9 + vLLM 0.32.0 runtime fixes.

Applies four verified fixes inside a vLLM 0.32.0 + vLLM-metax 0.32.0 site-packages tree:
  1. vllm/_custom_ops.py: omit the 8th arg ``scatter_idx`` when ``None`` so
     ``_moe_C.moe_align_block_size`` stays compatible with MACA 3.9 ``mcoplib 0.4.15``.
  2. vllm/model_executor/layers/rotary_embedding/common.py: import
     ``apply_rotary_emb`` from ``flash_attn.layers.rotary`` (MACA flash_attn)
     instead of ``vllm.vllm_flash_attn`` (which requires CUDA ``_vllm_fa2_C``).
  3. vllm_metax/models/qwen4_exp/metax/qsa.py: route BF16 QSA attention
     (``num_tokens > 0``) to ``ops/qsa_mxc550_fast.py`` (preserved from the MACA 3.9
     v0.30.0 base) + ``sigmoid(output_gate)`` so MXC550 avoids the GB300-tuned
     Triton split-K regression (5.6x–87.8x faster, cos=0.999994).
  4. Install ``gpuworks_maca_w8a8_lmhead.py`` + ``.pth`` hook (opt-in via
     ``METAX_W8A8_LMHEAD=1``).
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import shutil
import sysconfig

FIX_DIR = Path(__file__).resolve().parent
PTH_FILENAME = "gpuworks_maca_w8a8_lmhead.pth"
PTH_LINE = "import gpuworks_maca_w8a8_lmhead\n"

CUSTOM_OPS_OLD = """\
    torch.ops._moe_C.moe_align_block_size(
        topk_ids,
        num_experts,
        block_size,
        sorted_token_ids,
        experts_ids,
        num_tokens_post_pad,
        expert_map,
        scatter_idx,
    )"""

CUSTOM_OPS_NEW = """\
    if scatter_idx is None:
        torch.ops._moe_C.moe_align_block_size(
            topk_ids,
            num_experts,
            block_size,
            sorted_token_ids,
            experts_ids,
            num_tokens_post_pad,
            expert_map,
        )
    else:
        torch.ops._moe_C.moe_align_block_size(
            topk_ids,
            num_experts,
            block_size,
            sorted_token_ids,
            experts_ids,
            num_tokens_post_pad,
            expert_map,
            scatter_idx,
        )"""

ROTARY_OLD = "        from vllm.vllm_flash_attn.layers.rotary import apply_rotary_emb"
ROTARY_NEW = "        from flash_attn.layers.rotary import apply_rotary_emb"

QSA_OLD = """\
        from .ops.qsa import qsa_sparse_paged_attention

        qsa_sparse_paged_attention(
            query[:num_tokens],
            key_cache,
            value_cache,
            logical_indices,
            attn_metadata.block_table,
            token_to_req,
            use_prefill_config,
            output[:num_tokens],
            k_scale=k_scale,
            v_scale=v_scale,
            output_gate=output_gate[:num_tokens],
        )"""

QSA_NEW = """\
        if (
            k_scale is None
            and v_scale is None
            and key_cache.dtype == torch.bfloat16
            and num_tokens > 0
        ):
            from .ops.qsa_mxc550_fast import (
                qsa_sparse_paged_attention as qsa_fast_attn,
            )

            qsa_fast_attn(
                query[:num_tokens],
                key_cache,
                value_cache,
                logical_indices,
                attn_metadata.block_table,
                token_to_req,
                use_prefill_config,
                output[:num_tokens],
                compress_ratio=layer.indexer.compress_ratio,
            )
            out_slice = output[:num_tokens]
            out_slice.mul_(torch.sigmoid(output_gate[:num_tokens].reshape_as(out_slice)))
        else:
            from .ops.qsa import qsa_sparse_paged_attention

            qsa_sparse_paged_attention(
                query[:num_tokens],
                key_cache,
                value_cache,
                logical_indices,
                attn_metadata.block_table,
                token_to_req,
                use_prefill_config,
                output[:num_tokens],
                k_scale=k_scale,
                v_scale=v_scale,
                output_gate=output_gate[:num_tokens],
            )"""


def _patch_exact(path: Path, old: str, new: str, label: str, dry_run: bool) -> str:
    if not path.is_file():
        raise FileNotFoundError(f"{label}: missing target file {path}")
    text = path.read_text(encoding="utf-8")
    if new in text:
        return "already_applied"
    count = text.count(old)
    if count != 1:
        raise RuntimeError(
            f"{label}: expected exactly 1 occurrence of target block in {path}, found {count}"
        )
    if not dry_run:
        path.write_text(text.replace(old, new, 1), encoding="utf-8")
    return "patched"


def install_all(site_packages: Path, dry_run: bool = False) -> dict[str, str]:
    results: dict[str, str] = {}

    results["moe_align_block_size"] = _patch_exact(
        site_packages / "vllm" / "_custom_ops.py",
        CUSTOM_OPS_OLD,
        CUSTOM_OPS_NEW,
        "moe_align_block_size",
        dry_run,
    )
    results["rotary_embedding"] = _patch_exact(
        site_packages
        / "vllm"
        / "model_executor"
        / "layers"
        / "rotary_embedding"
        / "common.py",
        ROTARY_OLD,
        ROTARY_NEW,
        "rotary_embedding",
        dry_run,
    )

    fast_qsa = (
        site_packages
        / "vllm_metax"
        / "models"
        / "qwen4_exp"
        / "metax"
        / "ops"
        / "qsa_mxc550_fast.py"
    )
    if not fast_qsa.is_file():
        raise FileNotFoundError(
            f"qsa_mxc550_fast: expected preserved MACA 3.9 QSA backend at {fast_qsa}"
        )
    results["qsa_mxc550_fast_dispatch"] = _patch_exact(
        site_packages
        / "vllm_metax"
        / "models"
        / "qwen4_exp"
        / "metax"
        / "qsa.py",
        QSA_OLD,
        QSA_NEW,
        "qsa_mxc550_fast_dispatch",
        dry_run,
    )

    hook_src = FIX_DIR / "gpuworks_maca_w8a8_lmhead.py"
    hook_dst = site_packages / "gpuworks_maca_w8a8_lmhead.py"
    pth_dst = site_packages / PTH_FILENAME
    if not dry_run:
        shutil.copy2(hook_src, hook_dst)
        pth_dst.write_text(PTH_LINE, encoding="utf-8")
    results["w8a8_lmhead_hook"] = "installed" if not dry_run else "dry_run"
    return results


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--site-packages",
        type=Path,
        default=Path(sysconfig.get_paths()["purelib"]),
        help="Target site-packages directory (defaults to current interpreter purelib).",
    )
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()
    res = install_all(args.site_packages, dry_run=args.dry_run)
    print(json.dumps(res, indent=2, sort_keys=True))


if __name__ == "__main__":
    main()
