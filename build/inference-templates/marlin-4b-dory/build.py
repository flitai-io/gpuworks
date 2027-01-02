"""Rebuild the GPUWorks template asset from local sources."""

import gzip
import hashlib
import io
import tarfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
MODEL = HERE.parents[2] / 'internal/server/inferencecatalog/seed/catalog/models' / 'simeronai/marlin-4b-dory'
OUTPUT = MODEL / 'assets/marlin-4b-dory.tar.gz'


def main():
    OUTPUT.parent.mkdir(parents=True, exist_ok=True)
    with OUTPUT.open('wb') as out, gzip.GzipFile(filename='', fileobj=out, mode='wb', mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as archive:
            for name in ['dory2.py', 'serve.py', 'single_chat.py']:
                root = HERE.parent / "single-sequence-chat" if name == "single_chat.py" else HERE
                data = (root / name).read_text(encoding='utf-8').encode('utf-8')
                entry = tarfile.TarInfo(name)
                entry.size = len(data)
                archive.addfile(entry, io.BytesIO(data))
    print(OUTPUT.name, OUTPUT.stat().st_size, hashlib.sha256(OUTPUT.read_bytes()).hexdigest())


if __name__ == '__main__':
    main()
