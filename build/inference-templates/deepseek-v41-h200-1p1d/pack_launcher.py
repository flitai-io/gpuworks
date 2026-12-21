"""Build a deterministic H200 asset using the existing 1P1D router and supervisor."""

import argparse
import gzip
import hashlib
import io
import re
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
SHARED = HERE.parent / 'deepseek-v41-h20-1p1d'
MODEL = (HERE.parents[2] / 'internal/server/inferencecatalog/seed/catalog/models'
         / 'deepseek-ai/deepseek-v4.1-flash-1214')
ASSET = MODEL / 'assets/h200-1p1d-launcher.tar.gz'


def contents():
    files = {name: (SHARED / name).read_bytes() for name in ('admission.py', 'pd_protocol.py', 'supervisor.py')}
    # Only the profile filename varies. Keep the H20 sources and their archive unchanged.
    for name, dest, expected in [('configuration.py', 'common_configuration.py', 2), ('router.py', 'router.py', 1)]:
        raw = (SHARED / name).read_bytes()
        if raw.count(b"'h20-1p1d.json'") != expected:
            raise ValueError(f'Review the shared profile loader in {name}')
        files[dest] = raw.replace(b"'h20-1p1d.json'", b"'h200-1p1d.json'")
    for name in ('configuration.py', 'h200-1p1d.json'):
        files[name] = (HERE / name).read_bytes()
    return {name: data.replace(b'\r\n', b'\n') for name, data in files.items()}


def pack(files):
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode='wb', filename='', mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as tar:
            for name, data in sorted(files.items()):
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                entry.mode = 0o644
                tar.addfile(entry, io.BytesIO(data))
    return buf.getvalue()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    files = contents()
    if args.check:
        # Compare the digest of the committed file across different zlib versions.
        model = (MODEL / 'model.yaml').read_text(encoding='utf-8')
        digest = hashlib.sha256(ASSET.read_bytes()).hexdigest()
        refs = re.findall(r'(?m)^  - file: assets/' + re.escape(ASSET.name) + r'\n    sha256: (\w+)$', model)
        if not refs or any(ref != digest for ref in refs):
            parser.exit(1, f'Update {ASSET.name} in model.yaml to SHA-256 {digest}\n')
        with tarfile.open(ASSET, 'r:gz') as tar:
            if tar.getnames() != sorted(files) or any(
                not member.isfile() or member.mtime or tar.extractfile(member).read() != files[member.name]
                for member in tar
            ):
                parser.exit(1, 'Rebuild the H200 launcher asset from its sources\n')
    else:
        ASSET.parent.mkdir(parents=True, exist_ok=True)
        ASSET.write_bytes(pack(files))
    print(ASSET.name, hashlib.sha256(ASSET.read_bytes()).hexdigest())


if __name__ == '__main__':
    main()
