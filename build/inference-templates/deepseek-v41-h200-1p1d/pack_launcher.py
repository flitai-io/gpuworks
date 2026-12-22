"""Build a deterministic H200 asset using the existing 1P1D router and supervisor."""

import argparse
import gzip
import hashlib
import io
import json
import re
from pathlib import Path
import tarfile

HERE = Path(__file__).resolve().parent
SHARED = HERE.parent / 'deepseek-v41-h20-1p1d'
MODEL = (HERE.parents[2] / 'internal/server/inferencecatalog/seed/catalog/models'
         / 'deepseek-ai/deepseek-v4.1-flash-1214')
ASSET = MODEL / 'assets/h200-1p1d-launcher.tar.gz'
OPTIMIZED_ASSET = MODEL / 'assets/h200-1p1d-optimized-launcher.tar.gz'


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


def optimized_contents():
    files = contents()
    # The production PD A archive must not depend on optional tuning code.
    # Add the tuning hook only to the second copy, at build time.
    anchor = b'    for role, files in overrides.items():\n'
    if files['configuration.py'].count(anchor) != 1:
        raise ValueError('Review the H200 make_commands hook')
    files['configuration.py'] = files['configuration.py'].replace(
        anchor,
        b'    from tuning import install\n'
        b'    install(Path(overlay.name), sites, overrides)\n' + anchor,
    )
    for name in ('tuning.py', 'h200_tiles.py', 'h200_fp8_columns.py'):
        files[name] = (HERE / name).read_bytes().replace(b'\r\n', b'\n')
    profile = json.loads(files['h200-1p1d.json'])
    for worker in profile['roles'].values():
        args = worker['args']
        index = args.index('--speculative-dspark-block-size') + 1
        if args[index] != '5':
            raise ValueError('PD A draft block size changed')
        args[index] = '4'
    files['h200-1p1d.json'] = (json.dumps(profile, indent=2) + '\n').encode()
    return files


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


def process(asset, files, check):
    if check:
        # Compare the digest of the committed file across different zlib versions.
        model = (MODEL / 'model.yaml').read_text(encoding='utf-8')
        digest = hashlib.sha256(asset.read_bytes()).hexdigest()
        refs = re.findall(r'(?m)^  - file: assets/' + re.escape(asset.name) + r'\n    sha256: (\w+)$', model)
        if not refs or any(ref != digest for ref in refs):
            raise ValueError(f'Update {asset.name} in model.yaml to SHA-256 {digest}')
        with tarfile.open(asset, 'r:gz') as tar:
            if tar.getnames() != sorted(files) or any(
                not member.isfile() or member.mtime or tar.extractfile(member).read() != files[member.name]
                for member in tar
            ):
                raise ValueError(f'Rebuild {asset.name} from its sources')
    else:
        asset.parent.mkdir(parents=True, exist_ok=True)
        asset.write_bytes(pack(files))
    print(asset.name, hashlib.sha256(asset.read_bytes()).hexdigest())


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--check', action='store_true')
    args = parser.parse_args()
    process(ASSET, contents(), args.check)
    process(OPTIMIZED_ASSET, optimized_contents(), args.check)


if __name__ == '__main__':
    main()
