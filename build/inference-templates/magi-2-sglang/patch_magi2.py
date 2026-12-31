#!/usr/bin/env python3
"""Pre-start helper for MAGI-2 SGLang Diffusion templates.

1. Optionally injects load-time BF16 dense LoRA fusion (SGLANG_MAGI2_LORA_PATH)
   into SGLang's magi2_packed.py loader (idempotent).
2. Assembles a unified MAGI-2 pipeline root from mounted component directories
   and materializes audio_latent_stats.safetensors when missing from a quantized
   base checkpoint.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import importlib.util
import os
from pathlib import Path

AUDIO_LATENT_STATS_SHA256 = "5a8b278f115f7dc8e4ef2a3a6b3e49037e380383d6c8f2d9e715eaa44098ff2d"
AUDIO_LATENT_STATS_B64 = (
    "mAAAAAAAAAB7Il9fbWV0YWRhdGFfXyI6eyJmb3JtYXQiOiJwdCJ9LCJtZWFuIjp7ImR0eXBlIjoi"
    "RjMyIiwic2hhcGUiOls2NF0sImRhdGFfb2Zmc2V0cyI6WzAsMjU2XX0sInN0ZCI6eyJkdHlwZSI6"
    "IkYzMiIsInNoYXBlIjpbNjRdLCJkYXRhX29mZnNldHMiOlsyNTYsNTEyXX19IFUXkD5evr2+lgTg"
    "vp9xwT4Yd8O9n3IAP5q0ob5E2xE/RIdAvPiKnr4HJ0I+/aTCPgQ6O0BINhc9nu6cPZIhBz3DgM2+"
    "MIFbvUYJkr9j8fO+SrKuPSO7Uj1Bgy2+WU+tPKpDDj761DE8MxZNPW6jwT0XuNy9l1XYvT0pf7/r"
    "rQG+aM76uyqPtr5wlYc9y0lYvimzcb743RQ+mpXFPlJGxD5qwGA97s1PPtKm6rzRk5o+ArfGPoNo"
    "1T6oclo+k4uxvSr+n74UQAE+JJf/u9F3p77QK567J4g6PpXYtTzswk+9LqmKPgET+D2SlwU+5nbP"
    "veatmr3RJJE+FvmVvUW3vj37Whc/xXQ1P0QWJT9LBSU/sioqP3ldZz+mmg0/zzJjP9wPDD897zo/"
    "29xsP9ttLz/5vMw/E+8QP1uwID+ESiA/HAg1Pw9kLT8W+28/ELE5PyGxUT8O24I/1esuP+nSXz+P"
    "qCQ/m68yP8bfMj8kKzs/mgtYPwFrLT8hPlw/xmwtPz/g4T6NCy8/iEceP1RXNj/Ek0U/Yk5IP6Fl"
    "TT88hUw/pS4dP/s7Rz98e/8+RG4SP6Cnmz8jMUk/AkY7P7plGz+NCTU/1ekgP3UCIj/AX2w/uTQ2"
    "P9U/LD+YaSc/lugUP8R4DT9zSCY/ke4rPzpBPz+XPCI/sB4zP9gPJT9WDR4/"
)

SENTINEL = "SGLANG_MAGI2_LORA_PATH"
ANCHOR = "            for idx, block in enumerate(model.blocks):"
HELPER = """

def _maybe_fuse_magi2_lora(model, checkpoint_key):
    import os
    from safetensors import safe_open
    lora_path = os.environ.get("SGLANG_MAGI2_LORA_PATH", "").strip()
    if not lora_path:
        return
    lora_scale = float(os.environ.get("SGLANG_MAGI2_LORA_SCALE", "1.0"))
    with safe_open(lora_path, framework="pt", device="cpu") as f:
        meta = f.metadata() or {}
        alpha = float(meta.get("lora_alpha", 32.0))
        rank = float(meta.get("lora_rank", 32.0))
        scale = (alpha / rank) * lora_scale
        keys = set(f.keys())
        fused = 0
        for target, dest in model.state_dict(keep_vars=True).items():
            if ".moe_mlp.experts." in target:
                continue
            key = checkpoint_key(target)
            if not key.endswith(".weight"):
                continue
            prefix = key.removesuffix(".weight")
            ka = prefix + ".lora_A"
            kb = prefix + ".lora_B"
            if ka not in keys or kb not in keys:
                continue
            a = f.get_tensor(ka).float()
            b = f.get_tensor(kb).float()
            delta = torch.matmul(b, a) * scale
            if delta.shape != dest.shape:
                raise ValueError(
                    f"MAGI-2 LoRA shape mismatch for {prefix}: "
                    f"delta={tuple(delta.shape)} dest={tuple(dest.shape)}"
                )
            dest.add_(delta.to(device=dest.device, dtype=dest.dtype))
            fused += 1
        print(
            f"[magi2-lora] Fused {fused} tensors from {lora_path} "
            f"(alpha={alpha}, rank={rank}, scale={scale})",
            flush=True,
        )
"""


def find_magi2_packed(explicit: Path | None = None) -> Path:
    if explicit is not None:
        return explicit
    spec = importlib.util.find_spec("sglang")
    if spec is None or not spec.submodule_search_locations:
        raise FileNotFoundError("sglang package not found in active Python environment")
    for root in spec.submodule_search_locations:
        cand = Path(root) / "multimodal_gen/runtime/loader/component_loaders/magi2_packed.py"
        if cand.is_file():
            return cand
    raise FileNotFoundError("magi2_packed.py not found under sglang package")


def patch_magi2_packed(target: Path) -> str:
    text = target.read_text(encoding="utf-8")
    if SENTINEL in text:
        return "already_patched"
    if ANCHOR not in text:
        raise RuntimeError(f"Expected block loop anchor not found in {target}")
    patched = text.replace(
        ANCHOR,
        "            _maybe_fuse_magi2_lora(model, checkpoint_key)\n" + ANCHOR,
        1,
    ) + HELPER
    target.write_text(patched, encoding="utf-8")
    return "patched"


def audio_latent_stats_bytes() -> bytes:
    raw = base64.b64decode(AUDIO_LATENT_STATS_B64)
    digest = hashlib.sha256(raw).hexdigest()
    if digest != AUDIO_LATENT_STATS_SHA256:
        raise RuntimeError(f"audio_latent_stats checksum mismatch: {digest}")
    return raw


def _resolve_base_dir(base_dir: Path) -> Path:
    # RadixArk/MAGI-2-INT4 places shards under v1/MAGI-2-int4/base/
    for candidate in (
        base_dir / "v1" / "MAGI-2-int4",
        base_dir / "MAGI-2-int4",
        base_dir,
    ):
        if (candidate / "base").is_dir() or any(candidate.glob("*.safetensors")):
            return candidate
    return base_dir


def prepare_workspace(
    output_dir: Path,
    base_dir: Path,
    text_encoder_dir: Path,
    turbo_vae_dir: Path,
    vae_dir: Path,
    ear_vae_dir: Path,
) -> None:
    output_dir.mkdir(parents=True, exist_ok=True)
    resolved_base = _resolve_base_dir(base_dir)
    base_dst = output_dir / "base"
    if base_dst.is_symlink():
        base_dst.unlink()
    base_dst.mkdir(parents=True, exist_ok=True)

    # Populate base/ with symlinks to read-only checkpoint entries so we can also
    # materialize audio_latent_stats.safetensors if the checkpoint repo omits it.
    for entry in sorted(resolved_base.iterdir()):
        link = base_dst / entry.name
        if link.is_symlink() or link.exists():
            continue
        link.symlink_to(entry)

    stats_path = base_dst / "audio_latent_stats.safetensors"
    if not stats_path.exists():
        stats_path.write_bytes(audio_latent_stats_bytes())

    for name, src in (
        ("text_encoder", text_encoder_dir),
        ("turbo_vae", turbo_vae_dir),
        ("vae", vae_dir),
        ("ear_vae", ear_vae_dir),
    ):
        dst = output_dir / name
        if dst.is_symlink():
            dst.unlink()
        if not dst.exists():
            dst.symlink_to(src)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--patch-sglang", action="store_true")
    ap.add_argument("--magi2-packed", type=Path, default=None)
    ap.add_argument("--prepare-dir", type=Path, default=None)
    ap.add_argument("--base", type=Path, default=None)
    ap.add_argument("--text-encoder", type=Path, default=None)
    ap.add_argument("--turbo-vae", type=Path, default=None)
    ap.add_argument("--vae", type=Path, default=None)
    ap.add_argument("--ear-vae", type=Path, default=None)
    args = ap.parse_args()

    if args.patch_sglang:
        target = find_magi2_packed(args.magi2_packed)
        status = patch_magi2_packed(target)
        print(f"[magi2-patch] {status}: {target}", flush=True)

    if args.prepare_dir is not None:
        missing = [
            k
            for k in ("base", "text_encoder", "turbo_vae", "vae", "ear_vae")
            if getattr(args, k) is None
        ]
        if missing:
            raise SystemExit(f"--prepare-dir requires: {', '.join(missing)}")
        prepare_workspace(
            output_dir=args.prepare_dir,
            base_dir=args.base,
            text_encoder_dir=args.text_encoder,
            turbo_vae_dir=args.turbo_vae,
            vae_dir=args.vae,
            ear_vae_dir=args.ear_vae,
        )
        print(f"[magi2-patch] prepared workspace at {args.prepare_dir}", flush=True)


if __name__ == "__main__":
    main()
