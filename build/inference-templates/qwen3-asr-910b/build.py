"""Build the 910B catalog asset from the original runner module and reviewed diff."""
import argparse
import gzip
import hashlib
import io
from pathlib import Path
import subprocess
import tarfile
import tempfile

from prepare import BASE_SHA256, MODULE, PATCHED_SHA256, verify

HERE = Path(__file__).resolve().parent
OUTPUT = (HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models"
          / "qwen/qwen3-asr-1.7b/assets/runtime-910b.tar.gz")


def build(base_root):
    source = base_root / MODULE.relative_to("/")
    verify(source, BASE_SHA256)
    with tempfile.TemporaryDirectory() as staging:
        patched = Path(staging) / source.name
        subprocess.run(["patch", "--batch", "--forward", "--fuzz=0", "-o", str(patched),
                        "-i", str(HERE / "patches/audio-encoder-conv2d.patch"), str(source)],
                       check=True)
        verify(patched, PATCHED_SHA256)
        members = {f"payload/{source.name}": patched.read_bytes()}
    for name in ("prepare.py", "LICENSE.txt"):
        members[name] = (HERE / name).read_bytes()
    result = io.BytesIO()
    with gzip.GzipFile(fileobj=result, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as archive:
            for name, data in sorted(members.items()):
                entry = tarfile.TarInfo(name)
                entry.size, entry.mode = len(data), 0o644
                archive.addfile(entry, io.BytesIO(data))
    return result.getvalue()


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base-root", required=True, type=Path,
                        help="root of the extracted cann9.2-910b-vllm0.32.0rc1-r1 runner")
    parser.add_argument("--output", type=Path, default=OUTPUT)
    args = parser.parse_args()
    data = build(args.base_root)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_bytes(data)
    print(f"{hashlib.sha256(data).hexdigest()}  {len(data)}  {args.output.name}")
