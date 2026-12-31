"""Stage the verified vLLM audio encoder and import hook for this instance."""
import hashlib
from pathlib import Path
import shutil
import sys
import tempfile

MODULE = Path("/vllm-workspace/vllm/vllm/model_executor/models/qwen3_omni_moe_thinker.py")
RUNNER_IMAGE = "gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1"
BASE_SHA256 = "e4e828e78b884568ab94260b51dffb59109b97fd8786cfdb86ba2e0ebdae9d51"
PATCHED_SHA256 = "5ea881e378447a5dbd6178563fef463d43ec1f5c48a0d8315f0abad6fd866f2d"

IMPORT_HOOK = """\
from importlib.machinery import PathFinder
from importlib.util import module_from_spec, spec_from_file_location
from pathlib import Path
import sys


class _ASRFinder:
    def find_spec(self, fullname, path=None, target=None):
        if fullname == "vllm.model_executor.models.qwen3_omni_moe_thinker":
            module = Path(__file__).with_name("qwen3_omni_moe_thinker.py")
            return spec_from_file_location(fullname, module)
        return None


sys.meta_path.insert(0, _ASRFinder())


def _chain_sitecustomize():
    own_dir = Path(__file__).resolve().parent
    remaining = []
    for entry in sys.path:
        try:
            if Path(entry or ".").resolve() == own_dir:
                continue
        except OSError:
            pass
        remaining.append(entry)
    spec = PathFinder.find_spec("sitecustomize", remaining)
    if spec is None or spec.loader is None:
        return
    module = module_from_spec(spec)
    spec.loader.exec_module(module)


_chain_sitecustomize()
"""


def verify(path, expected):
    if hashlib.sha256(path.read_bytes()).hexdigest() != expected:
        raise ValueError(f"Unexpected Qwen3-ASR module checksum: {path}")


def prepare(source):
    bundle = Path(__file__).resolve().parent
    try:
        verify(source, BASE_SHA256)
    except (FileNotFoundError, ValueError) as error:
        raise ValueError(
            "The vLLM source in this image is missing or incompatible with the "
            f"Qwen3-ASR 910B patch. Use the template image {RUNNER_IMAGE}."
        ) from error
    payload = bundle / "payload" / source.name
    verify(payload, PATCHED_SHA256)
    directory = Path(tempfile.mkdtemp(prefix="qwen3-asr-npu.", dir="/tmp"))
    shutil.copyfile(payload, directory / source.name)
    (directory / "sitecustomize.py").write_text(IMPORT_HOOK, encoding="utf-8")
    return directory


if __name__ == "__main__":
    directory = prepare(MODULE)
    print("[ASR-PATCH] Staged the NPU audio encoder patch", file=sys.stderr, flush=True)
    print(directory)
