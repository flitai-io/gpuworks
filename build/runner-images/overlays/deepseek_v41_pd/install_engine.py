"""Build the H20 engine from a digest-checked upstream archive and in-tree changes."""
import argparse
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.request


REVISION = 'a776851c97253bf6bb43e9de9dc543cd22d8de73'
ARCHIVE_SHA256 = 'ff6ba189ec8208681b1874978d7b5b988089f9f63031d10dc18515fcf86ec8a7'
PYTHON_TREE_SHA256 = '22c0c5f79f3761b11fa7a165068f629935feb1c8f2bd415101b7d8c54d84486d'
BACKPORTS = Path(__file__).resolve().parent / 'engine-backports'


def tree_sha256(directory):
    digest = hashlib.sha256()
    for path in sorted(directory.rglob('*'), key=lambda p: p.relative_to(directory).as_posix()):
        if path.is_symlink():
            data = os.readlink(path).encode()
        elif path.is_file():
            data = path.read_bytes()
        else:
            continue
        name = path.relative_to(directory).as_posix().encode()
        digest.update(name + b'\0' + hashlib.sha256(data).hexdigest().encode() + b'\n')
    return digest.hexdigest()


def prepare(archive, directory):
    with archive.open('rb') as stream:
        if hashlib.file_digest(stream, 'sha256').hexdigest() != ARCHIVE_SHA256:
            raise ValueError('SGLang archive SHA-256 mismatch')
    with tarfile.open(archive, 'r:gz') as tar:
        tar.extractall(directory, filter='data')
    source = directory / ('sglang-' + REVISION)
    for patch in sorted(BACKPORTS.rglob('*.patch')):
        subprocess.run(['patch', '--batch', '--forward', '--fuzz=0', '--silent', '-p1',
                        '--input', str(patch)], cwd=source, check=True)
    package = source / 'python'
    if tree_sha256(package) != PYTHON_TREE_SHA256:
        raise ValueError('SGLang Python source tree SHA-256 mismatch after applying backports')
    return package


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--wheel-dir', required=True, type=Path)
    args = parser.parse_args()
    url = 'https://codeload.github.com/sgl-project/sglang/tar.gz/' + REVISION
    with tempfile.TemporaryDirectory(prefix='gpuworks-sglang-source-') as tmp:
        directory = Path(tmp)
        archive = Path(__file__).resolve().parent / 'source-cache' / (ARCHIVE_SHA256 + '.tar.gz')
        if not archive.is_file():
            archive = directory / 'sglang.tar.gz'
            with urllib.request.urlopen(url, timeout=180) as response, archive.open('wb') as stream:
                shutil.copyfileobj(response, stream)
        package = prepare(archive, directory)
        env = dict(os.environ, SETUPTOOLS_SCM_PRETEND_VERSION_FOR_SGLANG='0.5.23+gpuworks.h20pd1',
                   SGLANG_BUILD_RUST_EXTS='none')
        subprocess.run([sys.executable, '-m', 'pip', 'wheel', '--no-build-isolation',
                        '--no-deps', '--wheel-dir', str(args.wheel_dir), str(package)], env=env, check=True)


if __name__ == '__main__':
    main()
