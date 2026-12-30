"""Build the offline MiniCPM-o 5.5 asset with stable tar and gzip headers."""
import gzip
import hashlib
import io
from pathlib import Path
import tarfile


HERE = Path(__file__).resolve().parent
MODEL = HERE.parents[2] / "internal/server/inferencecatalog/seed/catalog/models/openbmb/minicpm-o-5_5"


def main():
    asset = MODEL / "assets/minicpmo55.tar.gz"
    asset.parent.mkdir(parents=True, exist_ok=True)
    with asset.open("wb") as stream:
        with gzip.GzipFile(filename="", mode="wb", fileobj=stream, mtime=0) as gz:
            with tarfile.open(fileobj=gz, mode="w") as tar:
                for name in (
                    "apply.py",
                    "minicpmo55.patch",
                    "minicpmo55.json",
                    "release-int8-source.patch",
                ):
                    content = (HERE / name).read_bytes().replace(b"\r\n", b"\n")
                    tar.addfile(file_info(name, len(content)), io.BytesIO(content))
    print("sha256:", hashlib.sha256(asset.read_bytes()).hexdigest())
    print("size_bytes:", asset.stat().st_size)


def file_info(name, size):
    info = tarfile.TarInfo(name)
    info.size = size
    return info


if __name__ == "__main__":
    main()
