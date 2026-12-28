#!/usr/bin/env python3
"""Idempotent installer for Kunlunxin XRE SGLang runtime fixes."""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import shutil
import sysconfig

FIX_DIR = Path(__file__).resolve().parent
MODULE_FILENAME = "gpuworks_sglang_kunlun_perf.py"
PTH_FILENAME = "zzz_gpuworks_sglang_kunlun_perf.pth"
PTH_LINE = "import gpuworks_sglang_kunlun_perf\n"


def install_all(site_packages: Path, dry_run: bool = False) -> dict[str, str]:
    if not site_packages.is_dir():
        raise FileNotFoundError(f"site-packages directory does not exist: {site_packages}")
    src_mod = FIX_DIR / MODULE_FILENAME
    if not src_mod.is_file():
        raise FileNotFoundError(f"missing source module: {src_mod}")

    dst_mod = site_packages / MODULE_FILENAME
    dst_pth = site_packages / PTH_FILENAME
    if dst_mod.is_symlink():
        raise ValueError(f"refusing to overwrite symlink module target: {dst_mod}")
    if dst_pth.is_symlink():
        raise ValueError(f"refusing to overwrite symlink .pth target: {dst_pth}")
    if dst_mod.resolve() == src_mod.resolve():
        raise ValueError(f"target module resolves to source file: {dst_mod}")
    status = "dry_run"
    if not dry_run:
        shutil.copy2(src_mod, dst_mod)
        dst_pth.write_text(PTH_LINE, encoding="utf-8")
        status = "installed"
    return {
        "module": status,
        "pth": status,
        "target": str(dst_mod),
    }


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
