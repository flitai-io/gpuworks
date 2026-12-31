#!/usr/bin/env python3
"""Build and verify the deterministic Voxtral realtime pre-start patch asset."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
MODEL = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/mistralai/voxtral-mini-4b-realtime-2602"
TARGET = MODEL / "assets/voxtral-realtime-patch.tar.gz"
MEMBER = "voxtral_realtime_patch.py"


def build_bytes():
    data = (HERE / MEMBER).read_bytes().replace(b"\r\n", b"\n")
    entry = tarfile.TarInfo(MEMBER)
    entry.size = len(data)
    entry.mode = 0o644
    entry.mtime = 0
    entry.uid = 0
    entry.gid = 0
    entry.uname = ""
    entry.gname = ""
    output = io.BytesIO()
    with gzip.GzipFile(fileobj=output, mode="wb", filename="", mtime=0, compresslevel=9) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            archive.addfile(entry, io.BytesIO(data))
    return output.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="verify checked-in archive matches rebuilt bytes")
    args = parser.parse_args()
    content = build_bytes()
    if args.check:
        if not TARGET.is_file() or TARGET.read_bytes() != content:
            raise SystemExit(
                f"stale archive {TARGET}; rebuild with python3 -B build/inference-templates/voxtral-realtime/build.py"
            )
        return
    TARGET.parent.mkdir(parents=True, exist_ok=True)
    TARGET.write_bytes(content)
    print(f"{hashlib.sha256(content).hexdigest()}  {len(content)}  {TARGET}")


if __name__ == "__main__":
    main()
