#!/usr/bin/env python3
"""Idempotent runtime patch installer for Ling-3.3-flash on T-Head PPU-ZW810E (SGLang 1.0.0)."""

import importlib.util
import pathlib
import shutil
import subprocess
import sys

HERE = pathlib.Path(__file__).resolve().parent


def find_site_packages() -> pathlib.Path:
    spec = importlib.util.find_spec("sglang")
    if spec is None or not spec.submodule_search_locations:
        raise RuntimeError("Could not locate installed sglang package")
    return pathlib.Path(spec.submodule_search_locations[0]).parent


def install_files(site_packages: pathlib.Path) -> int:
    src_root = HERE / "files"
    count = 0
    for src in sorted(src_root.rglob("*")):
        if src.is_dir():
            continue
        rel = src.relative_to(src_root)
        dst = site_packages / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, dst)
        count += 1
    return count


def apply_unified_patch(site_packages: pathlib.Path, patch_path: pathlib.Path) -> str:
    # Check if already applied via reverse dry-run
    rev = subprocess.run(
        ["patch", "-p1", "-R", "--dry-run", "--silent", "-d", str(site_packages), "-i", str(patch_path)],
        capture_output=True,
        text=True,
    )
    if rev.returncode == 0:
        return "already applied"
    res = subprocess.run(
        ["patch", "-p1", "--forward", "-d", str(site_packages), "-i", str(patch_path)],
        capture_output=True,
        text=True,
    )
    if res.returncode != 0:
        raise RuntimeError(
            f"Failed to apply {patch_path.name}:\nSTDOUT:\n{res.stdout}\nSTDERR:\n{res.stderr}"
        )
    return "applied"


def patch_hf_config(site_packages: pathlib.Path) -> str:
    path = site_packages / "sglang/srt/hf_transformers/config.py"
    src = path.read_text(encoding="utf-8")
    marker = "normalize_rope_after_override"
    if marker in src:
        return "already patched"

    imp_old = "from sglang.srt.configs.deepseek_ocr import DeepseekVLV2Config\n"
    imp_new = (
        "from sglang.srt.configs.bailing_hybrid import BailingMoeV3VLConfig\n"
        + imp_old
    )
    if src.count(imp_old) != 1:
        raise RuntimeError(f"{path}: expected 1 DeepseekVLV2Config import, found {src.count(imp_old)}")
    src = src.replace(imp_old, imp_new, 1)

    hook_old = "            else:\n                setattr(config, key, value)\n"
    hook_new = (
        hook_old
        + "\n        if isinstance(config, BailingMoeV3VLConfig):\n"
        + "            config.normalize_rope_after_override(model_override_args)\n"
    )
    if src.count(hook_old) != 1:
        raise RuntimeError(f"{path}: expected 1 setattr override hook, found {src.count(hook_old)}")
    src = src.replace(hook_old, hook_new, 1)

    path.write_text(src, encoding="utf-8")
    return "patched"


def main() -> int:
    site_packages = find_site_packages()
    n_files = install_files(site_packages)
    p_status = apply_unified_patch(site_packages, HERE / "patches" / "pr61523_core.patch")
    c_status = patch_hf_config(site_packages)
    print(
        f"[ling33-flash-ppu-810e] installed {n_files} files, "
        f"pr61523_core.patch={p_status}, hf_transformers/config.py={c_status}",
        flush=True,
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
