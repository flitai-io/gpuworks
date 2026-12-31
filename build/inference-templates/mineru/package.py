#!/usr/bin/env python3
"""Reproduce and verify the offline MinerU logits processor catalog assets."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
ASSETS = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-2509-1.2b/assets"

ARTIFACTS = (
    ("mineru-logits.tar.gz", ("mineru_logits_processor.py", "LICENSE.txt", "UPSTREAM.md")),
    ("mineru-logits-v2.tar.gz", ("mineru_logits_processor_v2.py", "LICENSE.txt")),
)


def archive(names=("mineru_logits_processor.py", "LICENSE.txt", "UPSTREAM.md")):
    output = io.BytesIO()
    with gzip.GzipFile(fileobj=output, mode="wb", filename="", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as tar:
            for name in names:
                data = (HERE / name).read_bytes().replace(b"\r\n", b"\n")
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                entry.mode = 0o644
                entry.mtime = 0
                entry.uid = 0
                entry.gid = 0
                entry.uname = ""
                entry.gname = ""
                tar.addfile(entry, io.BytesIO(data))
    return output.getvalue()


def selected_artifacts(v1_only=False, v2_only=False):
    if v1_only and not v2_only:
        return (ARTIFACTS[0],)
    if v2_only and not v1_only:
        return (ARTIFACTS[1],)
    return ARTIFACTS


def check_artifacts(items=ARTIFACTS):
    stale = []
    for filename, names in items:
        target = ASSETS / filename
        expected = archive(names)
        if not target.is_file() or target.read_bytes() != expected:
            stale.append(target)
    return stale


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v1", action="store_true", help="only handle the legacy V1 processor archive")
    parser.add_argument("--v2", action="store_true", help="only handle the Model Runner V2 processor archive")
    parser.add_argument("--check", action="store_true", help="verify checked-in archives match rebuilt bytes")
    args = parser.parse_args()
    items = selected_artifacts(v1_only=args.v1, v2_only=args.v2)
    if args.check:
        stale = check_artifacts(items)
        if stale:
            paths = ", ".join(str(p) for p in stale)
            raise SystemExit(
                f"stale MinerU archive(s): {paths}; rebuild with python3 -B build/inference-templates/mineru/package.py"
            )
        return
    for filename, names in items:
        target = ASSETS / filename
        data = archive(names)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        print(hashlib.sha256(data).hexdigest(), len(data), target)


if __name__ == "__main__":
    main()
