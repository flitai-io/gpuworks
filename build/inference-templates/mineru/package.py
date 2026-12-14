#!/usr/bin/env python3
"""Reproduce the small, offline MinerU logits processor catalog asset."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
ASSETS = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/assets"


def archive(names=("mineru_logits_processor.py", "LICENSE.txt", "UPSTREAM.md")):
    output = io.BytesIO()
    with gzip.GzipFile(fileobj=output, mode="wb", filename="", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as tar:
            for name in names:
                data = (HERE / name).read_bytes().replace(b"\r\n", b"\n")
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                entry.mode = 0o644
                tar.addfile(entry, io.BytesIO(data))
    return output.getvalue()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v2", action="store_true", help="package the Model Runner V2 processor")
    args = parser.parse_args()
    target = ASSETS / ("mineru-logits-v2.tar.gz" if args.v2 else "mineru-logits.tar.gz")
    data = archive(("mineru_logits_processor_v2.py", "LICENSE.txt")) if args.v2 else archive()
    target.parent.mkdir(parents=True, exist_ok=True)
    target.write_bytes(data)
    print(hashlib.sha256(data).hexdigest(), len(data), target)
