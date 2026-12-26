#!/usr/bin/env python3
"""Rebuild or verify the Qwen4-35B-A3B Ascend 910B4 vLLM-Ascend 0.34.0rc1 DFlash2 overlay archive."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
ASSET = (
    HERE.parents[2]
    / "internal/server/inferencecatalog/seed/catalog/models/qwen/qwen4-35b-a3b"
    / "assets/qwen4-35b-a3b-910b4-v034-dflash2.tar.gz"
)

FILES = (
    ("apply_patches_v034.py", 0o644),
    ("chat_template.txt", 0o644),
    ("dflash2_fast_conv.py", 0o644),
    ("install.sh", 0o755),
    ("native_kv_offload_patch.py", 0o644),
    ("qsa_metadata_ascend.py", 0o644),
)


def build_archive_bytes() -> bytes:
    blob = io.BytesIO()
    with gzip.GzipFile(fileobj=blob, mode="wb", mtime=0, compresslevel=9) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            for name, mode in FILES:
                data = (HERE / name).read_bytes()
                member = tarfile.TarInfo(name)
                member.mode = mode
                member.size = len(data)
                member.mtime = 0
                member.uid = 0
                member.gid = 0
                member.uname = ""
                member.gname = ""
                tar.addfile(member, io.BytesIO(data))
    return blob.getvalue()


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify checked-in archive matches rebuild",
    )
    args = parser.parse_args()

    data = build_archive_bytes()
    digest = hashlib.sha256(data).hexdigest()

    if args.check:
        if not ASSET.is_file():
            raise SystemExit(f"Missing asset archive: {ASSET}")
        current = ASSET.read_bytes()
        if current != data:
            raise SystemExit(
                f"Asset mismatch for {ASSET}: checked-in SHA-256 "
                f"{hashlib.sha256(current).hexdigest()} ({len(current)} bytes) "
                f"!= rebuilt {digest} ({len(data)} bytes)"
            )
        print(f"OK {digest}  {len(data)} bytes  {ASSET.name}")
        return

    ASSET.parent.mkdir(parents=True, exist_ok=True)
    ASSET.write_bytes(data)
    print(f"{digest}  {len(data)} bytes  {ASSET.name}")


if __name__ == "__main__":
    main()
