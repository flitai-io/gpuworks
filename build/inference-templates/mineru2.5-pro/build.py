#!/usr/bin/env python3
"""Build the offline MinerU 4.5 logits processor asset; --check compares it."""
import gzip
import hashlib
import io
from pathlib import Path
import sys
import tarfile

HERE = Path(__file__).resolve().parent
TARGET = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/opendatalab/mineru2.5-pro-2605-1.2b/assets/mineru-logits.tar.gz"
FILES = (
    "LICENSE.txt",
    "README.md",
    "mineru_logits_processor/__init__.py",
    "mineru_logits_processor/ngram.py",
    "mineru_logits_processor/vllm_v1_no_repeat_ngram.py",
    "mineru_logits_processor/vllm_v2_no_repeat_ngram.py",
)


def archive():
    output = io.BytesIO()
    with gzip.GzipFile(fileobj=output, mode="wb", filename="", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as tar:
            for name in FILES:
                data = (HERE / name).read_bytes()
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                entry.mode = 0o644
                tar.addfile(entry, io.BytesIO(data))
    return output.getvalue()


def main():
    data = archive()
    if "--check" in sys.argv[1:]:
        if not TARGET.is_file() or TARGET.read_bytes() != data:
            sys.exit(f"{TARGET} is stale; run {Path(__file__).name}")
        return
    TARGET.parent.mkdir(parents=True, exist_ok=True)
    TARGET.write_bytes(data)
    print(hashlib.sha256(data).hexdigest(), len(data), TARGET)


if __name__ == "__main__":
    main()
