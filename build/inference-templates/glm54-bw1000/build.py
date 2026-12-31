#!/usr/bin/env python3
"""Build the deterministic Hygon BW1000 SGLang 0.5.23 runtime patch archive for GLM-5.4."""

import argparse
import gzip
import hashlib
import io
from pathlib import Path
import sys
import tarfile

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[2]
DEFAULT_TARGETS = [
    REPO_ROOT
    / "internal/server/inferencecatalog/seed/catalog/models/zai-org/glm-5.4/assets/glm54-bw1000.tar.gz",
]


MTP32_FILES = (
    "apply_vision.py",
    "apply_stripe.py",
    "glm54_hsw_kv.py",
    "glm54_hsw_layout.py",
    "glm54_hsw_stripes.py",
    "glm54_keep_edges.py",
)


def _mtp32_files(folder: Path) -> dict[str, bytes]:
    """Include only the reviewed runtime sources, never local experiments."""
    files = {}
    for name in MTP32_FILES:
        source = folder / name
        if source.is_symlink() or not source.is_file():
            raise ValueError(f"Expected regular MTP32 source: {name}")
        files[name] = source.read_bytes()
    return files


def _collect_files() -> dict[str, bytes]:
    files = {
        "apply_patch.py": (HERE / "apply_patch.py").read_bytes(),
    }
    files_dir = HERE / "files"
    for path in sorted(files_dir.rglob("*.py")):
        if "__pycache__" in path.parts:
            continue
        rel = path.relative_to(HERE).as_posix()
        files[rel] = path.read_bytes()
    return files


def build_bytes(*, mtp32: bool = False) -> bytes:
    """Return a deterministic gzip-compressed USTAR archive."""
    if mtp32:
        files = _mtp32_files(HERE / "mtp32")
    else:
        files = _collect_files()
    buf = io.BytesIO()
    with gzip.GzipFile(filename="", mode="wb", fileobj=buf, mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w", format=tarfile.USTAR_FORMAT) as tar:
            for name, content in sorted(files.items()):
                # A Windows checkout must produce the same package as CI.
                content = content.replace(b"\r\n", b"\n")
                info = tarfile.TarInfo(name)
                info.size = len(content)
                info.mode = 0o755 if name == "apply_patch.py" else 0o644
                info.mtime = 0
                info.uid = 0
                info.gid = 0
                info.uname = ""
                info.gname = ""
                tar.addfile(info, io.BytesIO(content))
    return buf.getvalue()


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify committed asset archive matches the deterministic build output.",
    )
    parser.add_argument(
        "--output",
        type=Path,
        action="append",
        help="Target archive path(s); defaults to the built-in catalog asset path.",
    )
    parser.add_argument(
        "--mtp32", action="store_true", help="Build the separate MTP32 add-on for the base GLM-5.4 patch."
    )
    args = parser.parse_args(argv)
    targets = args.output or (
        [DEFAULT_TARGETS[0].with_name("glm54-bw1000-mtp32.tar.gz")] if args.mtp32 else DEFAULT_TARGETS
    )
    data = build_bytes(mtp32=args.mtp32)
    digest = hashlib.sha256(data).hexdigest()

    if args.check:
        ok = True
        for target in targets:
            if not target.is_file():
                print(f"MISSING {target}", file=sys.stderr)
                ok = False
                continue
            existing = target.read_bytes()
            if existing != data:
                print(
                    f"DRIFT {target}: expected sha256={digest} ({len(data)} bytes), "
                    f"got sha256={hashlib.sha256(existing).hexdigest()} ({len(existing)} bytes)",
                    file=sys.stderr,
                )
                ok = False
        return 0 if ok else 1

    for target in targets:
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(data)
        print(f"{digest}  {len(data)}  {target.relative_to(REPO_ROOT)}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
