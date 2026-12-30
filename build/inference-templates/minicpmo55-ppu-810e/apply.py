"""Install the MiniCPM-o 5.5 backport in the container's PPU vLLM installation."""
import argparse
from importlib.util import find_spec
from pathlib import Path
import subprocess


def apply_patch(root, filename):
    patch = Path(__file__).with_name(filename).read_bytes()
    command = ["patch", "-p1", "--force", "--fuzz=0", "--no-backup-if-mismatch"]

    def check(direction):
        return subprocess.run(
            [*command, "--dry-run", direction], input=patch, cwd=root,
            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
        )

    # A restarted container may already have applied the complete patch.
    if not check("--reverse").returncode:
        return
    result = check("--silent")
    if result.returncode:
        raise RuntimeError("Unexpected PPU runner sources: " + result.stdout.decode())
    subprocess.run(command, input=patch, cwd=root, check=True)


def install_recipe(root):
    source = Path(__file__).with_name("minicpmo55.json")
    directory = root / "vllm_sail/model_executor/layers/quantization/online_conversion/recipes"
    if not directory.is_dir():
        raise RuntimeError(f"Missing SAIL online quantization recipes at {directory}")
    target = directory / source.name
    data = source.read_bytes()
    if target.exists():
        if target.read_bytes() != data:
            raise RuntimeError(f"Unexpected quantization recipe at {target}")
        return
    with target.open("xb") as stream:
        stream.write(data)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--w8a8", action="store_true")
    args = parser.parse_args()
    package = find_spec("vllm")
    if package is None or package.origin is None:
        raise RuntimeError("Expected vLLM in the runner's Python environment")
    root = Path(package.origin).resolve().parent.parent
    apply_patch(root, "minicpmo55.patch")
    if args.w8a8:
        apply_patch(root, "release-int8-source.patch")
        install_recipe(root)


if __name__ == "__main__":
    main()
