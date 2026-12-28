#!/usr/bin/env python3
"""Idempotent installer for Kunlunxin XRE vLLM runtime optimization hooks."""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import shutil
import sysconfig

FIX_DIR = Path(__file__).resolve().parent
PKG_NAME = "gpuworks_vllm_kunlun_perf"
PTH_FILENAME = "zzz_gpuworks_kunlun_perf.pth"
PTH_LINE = "import gpuworks_vllm_kunlun_perf\n"


def install_all(site_packages: Path, dry_run: bool = False) -> dict[str, str]:
    if not site_packages.is_dir():
        raise FileNotFoundError(f"site-packages directory does not exist: {site_packages}")
    src_pkg = FIX_DIR / PKG_NAME
    if not src_pkg.is_dir() or not (src_pkg / "__init__.py").is_file():
        raise FileNotFoundError(f"missing source package directory: {src_pkg}")

    dst_pkg = site_packages / PKG_NAME
    dst_pth = site_packages / PTH_FILENAME
    if dst_pkg.is_symlink():
        raise ValueError(f"refusing to overwrite symlink package target: {dst_pkg}")
    if dst_pth.is_symlink():
        raise ValueError(f"refusing to overwrite symlink .pth target: {dst_pth}")
    if dst_pkg.resolve() == src_pkg.resolve():
        raise ValueError(f"target package resolves to source directory: {dst_pkg}")
    status = "dry_run"
    if not dry_run:
        if dst_pkg.exists():
            shutil.rmtree(dst_pkg)
        shutil.copytree(
            src_pkg,
            dst_pkg,
            ignore=shutil.ignore_patterns("__pycache__", "*.pyc"),
        )
        dst_pth.write_text(PTH_LINE, encoding="utf-8")
        status = "installed"
    return {
        "package": status,
        "pth": status,
        "target": str(dst_pkg),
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
