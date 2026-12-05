#!/usr/bin/env python3
"""Assemble a complete offline distribution from explicitly listed clean assets.

Run in the remote build directory under a bounded cgroup. The map lists archive
paths and expected SHA-256 values; never recursively include a deployment tree.
"""
import argparse
import gzip
import io
import json
import os
from pathlib import Path, PurePosixPath
import tarfile
from common import PLUGIN_PACKAGE, digest, has_plugin_package, verify_plugin


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--assets', type=Path, required=True)
    p.add_argument('--gpuworks', type=Path, required=True, help='GPUWorks binary with plugin verify-file')
    p.add_argument('--gpuworks-db', type=Path, help='existing SQLite database with imported site trust')
    p.add_argument('--gpuworks-config', type=Path, help='server.yaml with trusted publisher issuers')
    p.add_argument('--output', type=Path, required=True)
    args = p.parse_args()
    inputs = json.loads(args.assets.read_text())
    if not has_plugin_package(inputs):
        p.error('signed plugin/cloud-agent.gwpkg, plugin_id and plugin_version are required')
    entries = []
    files = {}
    for name, spec in sorted(inputs['files'].items()):
        parts = PurePosixPath(name)
        if parts.is_absolute() or '..' in parts.parts or name == 'bundle.json':
            p.error('unsafe archive member')
        source = Path(spec['path'])
        if source.is_symlink() or not source.is_file():
            p.error('only explicit regular assets are allowed: ' + name)
        sha = digest(source)
        if spec.get('sha256') != sha:
            p.error('asset digest mismatch: ' + name)
        files[name] = {'bytes': source.stat().st_size, 'sha256': sha}
        entries.append((name, source))
    try:
        verify_plugin(args.gpuworks, args.gpuworks_config, Path(inputs['files'][PLUGIN_PACKAGE]['path']), inputs, db=args.gpuworks_db)
    except RuntimeError as exc:
        p.error(str(exc))
    manifest = {'schema': 1, 'platform': 'linux-amd64', 'plugin_id': inputs['plugin_id'], 'plugin_version': inputs['plugin_version'],
                'cube_version': '0.7.3', 'hermes_version': '0.22.6',
                'hermes_manifest': inputs['hermes_manifest'],
                'hermes_compatibility_sha256': inputs['hermes_compatibility_sha256'],
                'files': files}
    data = (json.dumps(manifest, indent=2, sort_keys=True) + '\n').encode()
    with args.output.open('xb') as output:
        with gzip.GzipFile(filename='', fileobj=output, mode='wb', mtime=0, compresslevel=3) as compressed:
            with tarfile.open(fileobj=compressed, mode='w|') as archive:
                info = tarfile.TarInfo('cloud-agent-offline/bundle.json')
                info.size, info.mode = len(data), 0o644
                archive.addfile(info, io.BytesIO(data))
                for name, path in entries:
                    info = tarfile.TarInfo('cloud-agent-offline/' + name)
                    info.size = path.stat().st_size
                    info.mode = 0o755 if os.access(path, os.X_OK) else 0o644
                    with path.open('rb') as source:
                        archive.addfile(info, source)
    result = {'file': args.output.name, 'bytes': args.output.stat().st_size,
              'MiB': args.output.stat().st_size / 1024**2,
              'sha256': digest(args.output), 'asset_count': len(files),
              'unpacked_bytes': sum(v['bytes'] for v in files.values()) + len(data)}
    args.output.with_suffix(args.output.suffix + '.sha256').write_text(result['sha256'] + '  ' + args.output.name + '\n')
    args.output.with_suffix(args.output.suffix + '.json').write_text(json.dumps(result, indent=2) + '\n')
    print(json.dumps(result))


if __name__ == '__main__':
    main()
