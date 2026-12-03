"""Install SHA-pinned prefill overrides without changing the decoder package."""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sysconfig


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def main():
    root = Path(__file__).resolve().parent
    manifest = json.loads((root / 'runtime-manifest.json').read_text())
    original = Path(sysconfig.get_path('purelib')) / 'sglang'
    prefill = root / 'prefill/sglang'
    shutil.copytree(original, prefill, ignore=shutil.ignore_patterns('__pycache__', '*.pyc'))
    for item in manifest['patches']:
        source = original / item['target']
        destination = prefill / item['target']
        patch = root / item['file']
        assert digest(source) == item['original_sha256'], str(source)
        assert digest(patch) == item['patch_sha256'], str(patch)
        subprocess.run(['patch', '--batch', '--fuzz=0', '-p1', '-i', str(patch)], cwd=prefill, check=True)
        if item['patched_newline'] == 'crlf':
            destination.write_bytes(destination.read_bytes().replace(b'\r\n', b'\n').replace(b'\n', b'\r\n'))
        assert digest(destination) == item['patched_sha256'], str(destination)
        assert digest(source) == item['original_sha256'], 'Decoder package was changed'
    for name, expected in manifest['runtime'].items():
        assert digest(root / 'runtime' / name) == expected, name
    (root / 'installed.json').write_text(json.dumps(manifest, indent=2) + '\n')
    print('Verified prefill override hashes; decoder package unchanged')


if __name__ == '__main__':
    main()
