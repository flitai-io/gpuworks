#!/usr/bin/env python3
"""Package an already-built cloud-agent binary for the generic plugin host."""
import argparse
import hashlib
import io
import json
from pathlib import Path
import tarfile

parser = argparse.ArgumentParser()
parser.add_argument("binary", type=Path)
parser.add_argument("output", type=Path)
args = parser.parse_args()
if args.output.exists():
    parser.error("output already exists")
digest = hashlib.sha256()
with args.binary.open("rb") as source:
    for chunk in iter(lambda: source.read(1024 * 1024), b""):
        digest.update(chunk)
manifest = {
    "schema_version": 1,
    "id": "cloud-agent",
    "name": "云端 Agent",
    "version": "0.3.2",
    "protocol": "gpuworks.plugin/v1",
    "executable": "cloud-agent",
    "sha256": digest.hexdigest(),
    "admin_path": "/v1/admin/ui",
    "portal": {"port": 28842, "path": "/"},
    "navigation": {"label": "云端 Agent", "after": "evaluations"},
}
with tarfile.open(args.output, "w:gz") as archive:
    data = json.dumps(manifest, ensure_ascii=False, indent=2).encode()
    info = tarfile.TarInfo("manifest.json")
    info.size = len(data)
    info.mode = 0o644
    archive.addfile(info, io.BytesIO(data))
    info = archive.gettarinfo(str(args.binary), "cloud-agent")
    info.mode = 0o755
    with args.binary.open("rb") as source:
        archive.addfile(info, source)
print(args.output)
