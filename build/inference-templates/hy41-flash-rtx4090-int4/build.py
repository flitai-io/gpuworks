"""Rebuild the small, deterministic RTX 4090 Indexer asset with stdlib only."""

import argparse
import gzip
import hashlib
import io
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
MODEL = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/tencent/hy4.1-flash"
TARGET = MODEL / "assets" / "hy41-flash-rtx4090-int4.tar.gz"


def build_bytes():
    buf = io.BytesIO()
    # Editors and Git on Windows may store the checked-out source with CRLF.
    body = (HERE / "apply_patch.py").read_text(encoding="utf-8").encode("utf-8")
    info = tarfile.TarInfo("apply_patch.py")
    info.size = len(body)
    info.mode = 0o644
    with gzip.GzipFile(fileobj=buf, mode="wb", filename="", mtime=0, compresslevel=9) as gz:
        with tarfile.open(mode="w", fileobj=gz, format=tarfile.USTAR_FORMAT) as archive:
            archive.addfile(info, io.BytesIO(body))
    return buf.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="Verify the committed asset without writing")
    args = parser.parse_args()
    content = build_bytes()
    if args.check:
        if not TARGET.is_file() or TARGET.read_bytes() != content:
            raise SystemExit(f"Stale asset. Rebuild with python3 {HERE / 'build.py'}")
    else:
        TARGET.parent.mkdir(parents=True, exist_ok=True)
        TARGET.write_bytes(content)
    print(f"{TARGET.name} sha256={hashlib.sha256(content).hexdigest()} size_bytes={len(content)}")


if __name__ == "__main__":
    main()
