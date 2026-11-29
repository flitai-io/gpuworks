"""Small shared helpers for the offline distribution; no package downloads."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile


PLUGIN_PACKAGE = 'plugin/cloud-agent.gwpkg'


def has_plugin_package(manifest):
    plugin_id = manifest.get('plugin_id')
    version = manifest.get('plugin_version')
    return (isinstance(plugin_id, str) and re.fullmatch(r'[a-z][a-z0-9_]{1,31}', plugin_id)
            and isinstance(version, str) and bool(version) and PLUGIN_PACKAGE in manifest.get('files', {}))


def verify_plugin(gpuworks, config, package, manifest, *, site=False, db=None):
    if not has_plugin_package(manifest):
        raise RuntimeError('offline bundle is missing the signed Hosted Agent .gwpkg or its identity')
    command = [gpuworks.resolve(), 'plugin', 'verify-file', '--file', package,
               '--id', manifest['plugin_id'], '--version', manifest['plugin_version']]
    if db is not None:
        command.extend(['--db', db.resolve(strict=True)])
    elif site:
        command.append('--site')
    if config is not None:
        command.extend(['--config', config.resolve(strict=True)])
    try:
        run(command, timeout=120, stdout=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError) as exc:
        raise RuntimeError('signed Hosted Agent package verification failed') from exc


def digest(path):
    h = hashlib.sha256()
    with Path(path).open('rb') as source:
        for block in iter(lambda: source.read(1024 * 1024), b''):
            h.update(block)
    return h.hexdigest()


def save(path, value):
    path = Path(path)
    temporary = path.with_name(path.name + '.tmp')
    fd = os.open(temporary, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, 'w') as stream:
        json.dump(value, stream, indent=2)
        stream.write('\n')
        stream.flush()
        os.fsync(stream.fileno())
    os.replace(temporary, path)


def extract(archive, destination):
    # The distribution is verified before use; still reject escaping paths,
    # devices and unsafe links when unpacking vendor archives.
    with tarfile.open(archive) as source:
        source.extractall(destination, filter='data')


def run(argv, *, timeout=60, **kwargs):
    return subprocess.run([str(v) for v in argv], check=True, timeout=timeout, **kwargs)


def owned_guest(root):
    proof = json.loads((Path(root) / 'isolation.json').read_text())
    if os.geteuid() != 0 or Path('/etc/cloud-agent-cube-vm').read_text().strip() != proof['vm_identity']:
        raise RuntimeError('owned guest root and exact VM identity required')
    if Path('/proc/sys/kernel/random/boot_id').read_text().strip() == proof['host_boot_id']:
        raise RuntimeError('refusing the physical host kernel')
    virt = subprocess.check_output(['systemd-detect-virt', '--vm'], text=True, timeout=5).strip()
    if virt not in ('kvm', 'qemu'):
        raise RuntimeError('verified KVM guest required')
    return proof


def verify(root):
    root = Path(root).resolve()
    manifest = json.loads((root / 'bundle.json').read_text())
    if manifest.get('schema') != 1 or manifest.get('platform') != 'linux-amd64':
        raise RuntimeError('unsupported offline bundle')
    for name, info in manifest['files'].items():
        path = root / name
        if path.is_symlink() or not path.resolve().is_relative_to(root) or not path.is_file():
            raise RuntimeError('invalid bundle member: ' + name)
        if path.stat().st_size != info['bytes'] or digest(path) != info['sha256']:
            raise RuntimeError('bundle checksum mismatch: ' + name)
    return manifest
