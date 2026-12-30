"""Install the MiniCPM-o 5.5 backport in the container's PPU vLLM installation."""
from importlib.util import find_spec
from pathlib import Path
import subprocess


def main():
    package = find_spec("vllm")
    if package is None or package.origin is None:
        raise RuntimeError("Expected vLLM in the runner's Python environment")
    root = Path(package.origin).resolve().parent.parent
    patch = Path(__file__).with_name("minicpmo55.patch").read_bytes()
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


if __name__ == "__main__":
    main()
