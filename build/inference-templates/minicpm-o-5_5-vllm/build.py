#!/usr/bin/env python3
"""Build deterministic tarball asset for MiniCPM-o 5.5 vLLM templates."""
from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import sys
import tarfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[2]
OUT_PATH = (
    REPO_ROOT
    / "internal"
    / "server"
    / "inferencecatalog"
    / "seed"
    / "catalog"
    / "models"
    / "openbmb"
    / "minicpm-o-5_5"
    / "assets"
    / "minicpmo55-vllm-patch.tar.gz"
)

FILES = [
    ("apply_patch.py", 0o755),
    ("files/image_processing_minicpmv4_6.py", 0o644),
    ("files/minicpmo.patch", 0o644),
    ("files/minicpmo5_5.py", 0o644),
    ("files/minicpmv4_6.py", 0o644),
    ("files/minicpmv4_7.py", 0o644),
    ("files/minicpmv4_7/__init__.py", 0o644),
    ("files/minicpmv4_7/configuration_minicpmv4_7.py", 0o644),
    ("files/minicpmv4_7/modeling_minicpmv4_7.py", 0o644),
    ("files/minicpmv4_7/modular_minicpmv4_7.py", 0o644),
    ("files/minicpmv4_7/processing_minicpmv4_7.py", 0o644),
    ("files/renderer_minicpmo5_5.py", 0o644),
]


def build_payload() -> bytes:
    raw = io.BytesIO()
    with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.PAX_FORMAT) as tf:
            for name, mode in sorted(FILES):
                src = HERE / name
                data = src.read_bytes()
                ti = tarfile.TarInfo(name=name)
                ti.size = len(data)
                ti.mode = mode
                ti.mtime = 0
                ti.uid = 0
                ti.gid = 0
                ti.uname = "root"
                ti.gname = "root"
                tf.addfile(ti, io.BytesIO(data))
    return raw.getvalue()


def build_tarball(out_path: Path = OUT_PATH) -> tuple[str, int]:
    out_path.parent.mkdir(parents=True, exist_ok=True)
    payload = build_payload()
    out_path.write_bytes(payload)
    return hashlib.sha256(payload).hexdigest(), len(payload)


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--check", action="store_true", help="Verify committed asset matches rebuilt bytes")
    args = ap.parse_args()
    if args.check:
        expected = build_payload()
        if not OUT_PATH.exists():
            print(f"MISSING {OUT_PATH}", file=sys.stderr)
            sys.exit(1)
        actual = OUT_PATH.read_bytes()
        if actual != expected:
            print(
                f"MISMATCH {OUT_PATH}: expected {hashlib.sha256(expected).hexdigest()} "
                f"got {hashlib.sha256(actual).hexdigest()}",
                file=sys.stderr,
            )
            sys.exit(1)
        print(f"OK {OUT_PATH} ({len(actual)} bytes, sha256={hashlib.sha256(actual).hexdigest()})")
        return
    digest, size = build_tarball()
    print(f"Wrote {OUT_PATH}")
    print(f"  size_bytes: {size}")
    print(f"  sha256:     {digest}")


if __name__ == "__main__":
    main()
