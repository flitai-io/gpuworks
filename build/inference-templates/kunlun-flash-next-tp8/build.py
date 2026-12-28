#!/usr/bin/env python3
"""Bind a locally qualified Flash-Next runner to an importable GPUWorks recipe."""
import argparse
from ipaddress import IPv6Address
import json
from pathlib import Path
import re
import subprocess
from tempfile import TemporaryDirectory


# A registry authority is optional. Repository path components cannot be
# empty and only the registry authority can contain a port.
COMPONENT = r"[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*"
HOST_LABEL = r"[a-z0-9](?:[a-z0-9-]*[a-z0-9])?"
HOST = rf"{HOST_LABEL}(?:\.{HOST_LABEL})*"
IMAGE_REF = re.compile(
    rf"(?P<repo>(?:(?P<host>{HOST}|\[[0-9a-fA-F:]+\])(?::(?P<port>[0-9]{{1,5}}))?/)?"
    rf"{COMPONENT}(?:/{COMPONENT})*)(?::[a-zA-Z0-9_][a-zA-Z0-9_.-]{{0,127}})?"
    r"@(?P<digest>sha256:[a-f0-9]{64})"
)


def pinned_image(value):
    """Return a repository and manifest digest without the optional tag."""
    match = IMAGE_REF.fullmatch(value)
    if match is None:
        raise ValueError("requires a repository and a lowercase SHA-256 manifest digest")
    host, port = match.group("host", "port")
    if port and not 1 <= int(port) <= 65535:
        raise ValueError("registry port is outside 1–65535")
    if host and host.startswith("["):
        IPv6Address(host[1:-1])
    return f"{match['repo']}@{match['digest']}"


def render_model_yaml(template, image):
    """Substitute the single @RUNNER@ placeholder with a JSON-encoded pinned ref."""
    if template.count("@RUNNER@") != 1:
        raise ValueError(f"expected exactly one @RUNNER@ placeholder, found {template.count('@RUNNER@')}")
    return template.replace("@RUNNER@", json.dumps(image))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--image", required=True, help="repository@sha256:<manifest digest>")
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--packer", type=Path, help="use an installed gpuworks-pack-catalog executable")
    args = parser.parse_args()
    try:
        image = pinned_image(args.image)
    except ValueError as exc:
        parser.error(f"--image {exc}")

    source = Path(__file__).resolve().parent
    with TemporaryDirectory() as directory:
        catalog = Path(directory)
        model = catalog / "models/qwen/qwen3.8-flash-next/model.yaml"
        model.parent.mkdir(parents=True)
        template = (source / "model.yaml").read_text(encoding="utf-8")
        model.write_text(render_model_yaml(template, image), encoding="utf-8")
        (catalog / "manifest.yaml").write_text((source / "manifest.yaml").read_text(encoding="utf-8"), encoding="utf-8")
        packer = args.packer or source / "gpuworks-pack-catalog"
        if args.packer or packer.is_file():
            command, workdir = [str(packer.resolve())], directory
        else:
            command, workdir = ["go", "run", "./cmd/gpuworks-pack-catalog"], source.parents[2]
        subprocess.run([*command,
                        "--catalog", directory, "--output", str(args.output.resolve())],
                       cwd=workdir, check=True)


if __name__ == "__main__":
    main()
