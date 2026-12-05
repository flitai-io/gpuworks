#!/usr/bin/env python3
"""Build a task-owned pinned Hermes OCI image without starting a Docker daemon.

Run only in the remote task directory, in a bounded cgroup. Dependency preparation
and both reviewed patches must already have passed. Existing assets are read only.
"""
import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path, PurePosixPath
import shutil
import subprocess
import tarfile


def digest_file(path):
    with path.open('rb') as source:
        return hashlib.file_digest(source, 'sha256').hexdigest()


def owned_directory(path):
    info = path.stat(follow_symlinks=False)
    if not path.is_dir() or path.is_symlink() or info.st_uid != os.geteuid() or info.st_mode & 0o022:
        raise ValueError(f'expected a task-owned directory without group or public write access: {path}')
    return path


def check_compile_tree(root):
    for directory, subdirectories, _ in os.walk(root):
        parent = owned_directory(Path(directory))
        if '__pycache__' in subdirectories:
            owned_directory(parent / '__pycache__')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--task-root', type=Path, required=True)
    parser.add_argument('--assets', type=Path, required=True)
    parser.add_argument('--envd', type=Path, required=True, help='official cubesandbox-base 2026.16 envd asset')
    args = parser.parse_args()
    try:
        root = owned_directory(args.task_root.absolute()).resolve(strict=True)
        if root == Path(root.anchor) or root == Path.home().resolve():
            raise ValueError('use a dedicated build directory')
        for name in ('image-oci', 'hermes-layer.tar', 'hermes-layer.tar.gz', 'image-provenance.json'):
            candidate = root / name
            if candidate.exists() or candidate.is_symlink():
                raise ValueError(f'refusing to overwrite an existing build output: {candidate}')
        source = owned_directory(root / 'git-source')
        venv = owned_directory(root / 'venv')
        site_packages = owned_directory(owned_directory(owned_directory(venv / 'lib') / 'python3.14') / 'site-packages')
        for tree in (source, site_packages):
            check_compile_tree(tree)
    except (OSError, ValueError) as error:
        parser.error(str(error))
    assets = args.assets.resolve(strict=True)
    os.environ["PYTHONDONTWRITEBYTECODE"] = "1"
    envd = args.envd.resolve(strict=True)
    envd_sha = '58a75cbde0fd1bb79befe77589ad34e49a0d6795ea5e36bba23ffaf93192caef'
    if digest_file(envd) != envd_sha:
        raise RuntimeError('official envd asset checksum mismatch')
    marker = json.loads((root / 'compat-marker.json').read_text())
    manifest = marker['manifest']
    canonical = json.dumps(manifest, sort_keys=True, separators=(',', ':'), ensure_ascii=True).encode('ascii')
    if hashlib.sha256(canonical).hexdigest() != marker['bundle_sha256']:
        raise RuntimeError('compatibility bundle changed')
    for name, digest in manifest['files'].items():
        if PurePosixPath(name).is_absolute() or '..' in PurePosixPath(name).parts or digest_file(source / name) != digest:
            raise RuntimeError('patched source proof failed')
    revision = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=source, text=True, timeout=5).strip()
    if revision != manifest['upstream_commit']:
        raise RuntimeError('upstream pin changed')
    oci = root / 'image-oci'
    oci.mkdir(mode=0o700)
    (oci / 'blobs/sha256').mkdir(parents=True)
    portable = assets / 'python/cpython-3.14.9-linux-x86_64-gnu'
    python = venv / 'bin/python'
    # Hash-based bytecode survives normalized tar timestamps and avoids cold
    # source compilation on each credential-rotating gateway restart.
    for host, target in [(source, '/opt/hermes/source'), (site_packages, '/opt/hermes/venv/lib/python3.14/site-packages')]:
        subprocess.run([str(python), '-m', 'compileall', '-q', '-j', '1', '--invalidation-mode', 'checked-hash', '-s', str(host), '-p', target, str(host)], check=True, timeout=90)

    def normalized(info):
        if '.git' in PurePosixPath(info.name).parts:
            return None
        if info.name == 'opt/hermes/venv/pyvenv.cfg':
            return None
        if info.name.startswith('opt/hermes/venv/bin/'):
            if info.issym() and PurePosixPath(info.name).name in ('python', 'python3', 'python3.14'):
                info.linkname = '/opt/python/bin/python3.14'
            else:
                return None
        info.uid = info.gid = 0
        info.uname = info.gname = 'root'
        # Preserve portable interpreter's original timestamps so its vendor
        # bytecode stays valid; our own code uses checked-hash bytecode.
        if not info.name.startswith('opt/python/'):
            info.mtime = 0
        return info

    def add_bytes(archive, name, data, mode=0o644):
        info = tarfile.TarInfo(name)
        info.size, info.mode, info.mtime = len(data), mode, 0
        archive.addfile(info, io.BytesIO(data))

    layer = root / 'hermes-layer.tar'
    with tarfile.open(layer, 'x') as archive:
        for host, target in [(source, 'opt/hermes/source'), (portable, 'opt/python'), (venv, 'opt/hermes/venv')]:
            archive.add(host, arcname=target, filter=normalized)
        # Standard Ubuntu git/runtime libraries only; no old Agent source,
        # gateway wrapper or private RPC is copied from the asset directory.
        archive.add(envd, arcname='usr/bin/envd', filter=normalized)
        for item in (assets / 'image-extras').iterdir():
            archive.add(item, arcname=item.name, filter=normalized)
        add_bytes(archive, 'opt/hermes/.gpuworks-compat.json', json.dumps(marker, sort_keys=True).encode())
        add_bytes(archive, 'opt/hermes/venv/pyvenv.cfg', b'home = /opt/python/bin\ninclude-system-site-packages = false\nversion = 3.14.9\nexecutable = /opt/python/bin/python3.14\n')
        add_bytes(archive, 'opt/hermes/venv/lib/python3.14/site-packages/gpuworks_hermes.pth', b'/opt/hermes/source\n')
        add_bytes(archive, 'opt/hermes/venv/bin/hermes', b'#!/opt/hermes/venv/bin/python\nfrom hermes_cli.main import main\nmain()\n', 0o755)
        directory = tarfile.TarInfo('workspace')
        directory.type, directory.mode = tarfile.DIRTYPE, 0o755
        archive.addfile(directory)
    uncompressed = 'sha256:' + digest_file(layer)
    compressed = root / 'hermes-layer.tar.gz'
    with layer.open('rb') as incoming, compressed.open('xb') as outgoing:
        with gzip.GzipFile(filename='', mode='wb', compresslevel=3, fileobj=outgoing, mtime=0) as target:
            shutil.copyfileobj(incoming, target, 1024 * 1024)
    layer_digest = 'sha256:' + digest_file(compressed)
    with tarfile.open(assets / 'ubuntu24-base.tar') as archive:
        index = json.load(archive.extractfile('index.json'))
        image = json.load(archive.extractfile('blobs/sha256/' + index['manifests'][0]['digest'].split(':')[1]))
        config = json.load(archive.extractfile('blobs/sha256/' + image['config']['digest'].split(':')[1]))
        for member in archive:
            if member.isfile() and member.name.startswith('blobs/sha256/') and len(PurePosixPath(member.name).parts) == 3:
                with archive.extractfile(member) as incoming, (oci / member.name).open('wb') as outgoing:
                    shutil.copyfileobj(incoming, outgoing, 1024 * 1024)
    destination = oci / 'blobs/sha256' / layer_digest.split(':')[1]
    shutil.move(compressed, destination)
    config['rootfs']['diff_ids'].append(uncompressed)
    config.setdefault('history', []).append({'created_by': 'GPUWorks pinned Hermes public API with explicit reviewed compatibility bundle'})
    config['config'].update({'Env': ['PATH=/opt/hermes/venv/bin:/opt/python/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin', 'LANG=C.UTF-8', 'PYTHONUNBUFFERED=1'], 'WorkingDir': '/workspace', 'Cmd': ['sleep', 'infinity'], 'Labels': {'io.gpuworks.hermes.revision': revision, 'io.gpuworks.hermes.compatibility': marker['bundle_sha256'], 'io.cubesandbox.envd.sha256': envd_sha}})

    def blob(value):
        data = json.dumps(value, sort_keys=True, separators=(',', ':')).encode()
        digest = 'sha256:' + hashlib.sha256(data).hexdigest()
        (oci / 'blobs/sha256' / digest.split(':')[1]).write_bytes(data)
        return digest, len(data)

    config_digest, config_size = blob(config)
    image['config'].update(digest=config_digest, size=config_size)
    image['layers'].append({'mediaType': 'application/vnd.oci.image.layer.v1.tar+gzip', 'digest': layer_digest, 'size': destination.stat().st_size})
    image['mediaType'] = 'application/vnd.oci.image.manifest.v1+json'
    image_digest, image_size = blob(image)
    (oci / 'oci-layout').write_text('{"imageLayoutVersion":"1.0.0"}')
    (oci / 'index.json').write_text(json.dumps({'schemaVersion': 2, 'manifests': [{'mediaType': image['mediaType'], 'digest': image_digest, 'size': image_size, 'platform': {'os': 'linux', 'architecture': 'amd64'}}]}))
    result = {'upstream_commit': revision, 'python': '3.14.9', 'compatibility_bundle_sha256': marker['bundle_sha256'], 'base_manifest_digest': index['manifests'][0]['digest'], 'manifest_digest': image_digest, 'config_digest': config_digest, 'oci_layout': str(oci), 'image_layer_bytes': destination.stat().st_size, 'official_envd_sha256': envd_sha, 'build_cpu_millicores': 2000, 'build_memory_mib': 2048, 'probe_port': 49983, 'gateway_port': 8642}
    with (root / 'image-provenance.json').open('x') as provenance:
        provenance.write(json.dumps(result, indent=2) + '\n')
    layer.unlink()
    print(json.dumps(result))


if __name__ == '__main__':
    main()
