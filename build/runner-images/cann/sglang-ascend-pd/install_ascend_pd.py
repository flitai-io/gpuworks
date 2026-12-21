"""Install Ascend HCCL RoCE PD support and Triton prefill JIT-stall fixes into SGLang.

Two complementary sets of anchored edits:

1. **Dynamic nP x mD CANN HCCL RoCE PD backend** (opt-in via ``SGLANG_ASCEND_PD_HCCL=1``,
   pdmode ``sglang-ascend-hccl``): compiles ``hccl_kv_te.cpp`` into
   ``libhccl_kv_te.so`` and dispatches ``AscendTransferEngine`` to
   ``AscendHcclTransferEngine`` when ``SGLANG_ASCEND_PD_HCCL=1``. Inert when
   unset so ``memfabric_hybrid`` keeps its upstream behavior on newer drivers.

2. **Ascend Triton runtime JIT-stall elimination** (applies to all Ascend
   prefill workloads):
   - ``srt/hardware_backend/npu/allocator_npu.py``: defaults ``alloc_extend``
     to ``alloc_extend_naive`` (pure PyTorch NPU ops) instead of
     ``sgl_kernel_npu``'s ``alloc_extend_kernel``, which passed
     ``next_power_of_2(bs)`` and ``next_power_of_2(extend_num_tokens)`` as
     ``tl.constexpr`` and triggered a ~2.3s ``bishengir`` recompile on every
     unseen power-of-2 bucket (opt back in with ``SGLANG_ASCEND_TRITON_ALLOC_EXTEND=1``).
   - ``sgl_kernel_npu/norm/split_qkv_rmsnorm_rope.py``: marks ``batch_size`` in
     ``do_not_specialize`` so ``num_tokens % 16 == 0`` vs ``!= 0`` does not
     trigger a ~4.7s ``bishengir`` recompile.
   - ``kernels/ops/memory/common.py`` & ``kernels/ops/attention/position.py``:
     marks dynamic pointer arguments in ``do_not_specialize`` to prevent
     alignment-flip recompiles.

Every edit is anchored on exact source text and fails loudly if an anchor is
missing.
"""

from __future__ import annotations

import argparse
import importlib.util
import os
from pathlib import Path
import shutil
import subprocess
import sys

HERE = Path(__file__).resolve().parent
DEFAULT_NATIVE_OUT = Path("/opt/gpuworks/sglang-ascend-pd/libhccl_kv_te.so")

TRANSFER_ENGINE_ANCHOR = """class AscendTransferEngine(MooncakeTransferEngine):

    def __init__(
        self,
        hostname: str,
        npu_id: int,
        disaggregation_mode: DisaggregationMode,
    ):"""

TRANSFER_ENGINE_PATCHED = """class AscendTransferEngine(MooncakeTransferEngine):

    def __new__(cls, hostname: str, npu_id: int, disaggregation_mode: DisaggregationMode):
        if os.environ.get("SGLANG_ASCEND_PD_HCCL") == "1":
            from sglang.srt.disaggregation.ascend.hccl_transfer_engine import (
                AscendHcclTransferEngine,
            )

            return AscendHcclTransferEngine(hostname, npu_id, disaggregation_mode)
        return super().__new__(cls)

    def __init__(
        self,
        hostname: str,
        npu_id: int,
        disaggregation_mode: DisaggregationMode,
    ):"""

ALLOCATOR_ANCHOR = """import torch"""
ALLOCATOR_IMPORT_PATCHED = """import os

import torch"""

ALLOCATOR_BRANCH_ANCHOR = """        if num_new_pages_item < 200:"""
ALLOCATOR_BRANCH_PATCHED = (
    """        if os.environ.get("SGLANG_ASCEND_TRITON_ALLOC_EXTEND") == "1" and num_new_pages_item < 200:"""
)

ROPE_ANCHOR = """@triton.jit
def split_qkv_rmsnorm_rope_kernel("""
ROPE_PATCHED = """@triton.jit(do_not_specialize=["batch_size"])
def split_qkv_rmsnorm_rope_kernel("""

WRITE_REQ_ANCHOR = """@triton.jit
def write_req_to_token_pool_triton("""
WRITE_REQ_PATCHED = """@triton.jit(
    do_not_specialize=[
        "req_pool_indices",
        "prefix_tensors",
        "pre_lens",
        "seq_lens",
        "extend_lens",
        "out_cache_loc",
    ]
)
def write_req_to_token_pool_triton("""

COMPUTE_POS_ANCHOR = """@triton.jit
def compute_position_kernel("""
COMPUTE_POS_PATCHED = """@triton.jit(
    do_not_specialize=[
        "positions",
        "extend_start_loc",
        "extend_prefix_lens",
        "extend_seq_lens",
    ]
)
def compute_position_kernel("""


def _locate_package(name: str) -> Path:
    spec = importlib.util.find_spec(name)
    if spec is None or not spec.submodule_search_locations:
        raise RuntimeError(f"Cannot locate package {name!r}")
    return Path(list(spec.submodule_search_locations)[0]).resolve()


def _edit_once(path: Path, old: str, new: str, marker: str) -> bool:
    text = path.read_text(encoding="utf-8")
    if marker in text:
        return False
    count = text.count(old)
    if count != 1:
        raise RuntimeError(f"{path}: anchor found {count} times, want 1")
    updated = text.replace(old, new, 1)
    compile(updated, str(path), "exec")
    path.write_text(updated, encoding="utf-8")
    return True


def build_native_lib(output_path: Path, ascend_home: Path) -> Path:
    src = HERE / "hccl_kv_te.cpp"
    include_dir = ascend_home / "include"
    lib_dir = ascend_home / "lib64"
    if not (include_dir / "hccl" / "hccl.h").is_file():
        raise RuntimeError(f"CANN HCCL header missing under {include_dir}")
    output_path.parent.mkdir(parents=True, exist_ok=True)
    cmd = [
        "g++",
        "-shared",
        "-fPIC",
        "-O2",
        "-std=c++17",
        str(src),
        "-o",
        str(output_path),
        f"-I{include_dir}",
        f"-L{lib_dir}",
        "-lhccl",
        "-lascendcl",
    ]
    subprocess.run(cmd, check=True)
    return output_path


def install(
    sglang_root: Path,
    sgl_kernel_npu_root: Path | None,
    *,
    skip_native_build: bool = False,
    native_out: Path = DEFAULT_NATIVE_OUT,
    ascend_home: Path = Path("/usr/local/Ascend/ascend-toolkit/latest"),
) -> None:
    ascend_dir = sglang_root / "srt" / "disaggregation" / "ascend"
    hccl_mod = ascend_dir / "hccl_transfer_engine.py"
    shutil.copyfile(HERE / "ascend_hccl_transfer_engine.py", hccl_mod)
    compile(hccl_mod.read_text(encoding="utf-8"), str(hccl_mod), "exec")

    te_path = ascend_dir / "transfer_engine.py"
    _edit_once(te_path, TRANSFER_ENGINE_ANCHOR, TRANSFER_ENGINE_PATCHED, "SGLANG_ASCEND_PD_HCCL")

    alloc_path = sglang_root / "srt" / "hardware_backend" / "npu" / "allocator_npu.py"
    if "import os" not in alloc_path.read_text(encoding="utf-8"):
        _edit_once(alloc_path, ALLOCATOR_ANCHOR, ALLOCATOR_IMPORT_PATCHED, "import os\n\nimport torch")
    _edit_once(
        alloc_path,
        ALLOCATOR_BRANCH_ANCHOR,
        ALLOCATOR_BRANCH_PATCHED,
        "SGLANG_ASCEND_TRITON_ALLOC_EXTEND",
    )

    write_req_path = sglang_root / "kernels" / "ops" / "memory" / "common.py"
    _edit_once(write_req_path, WRITE_REQ_ANCHOR, WRITE_REQ_PATCHED, "do_not_specialize=[")

    pos_path = sglang_root / "kernels" / "ops" / "attention" / "position.py"
    _edit_once(pos_path, COMPUTE_POS_ANCHOR, COMPUTE_POS_PATCHED, "do_not_specialize=[")

    if sgl_kernel_npu_root is not None:
        rope_path = sgl_kernel_npu_root / "norm" / "split_qkv_rmsnorm_rope.py"
        if rope_path.is_file():
            _edit_once(rope_path, ROPE_ANCHOR, ROPE_PATCHED, 'do_not_specialize=["batch_size"]')

    if not skip_native_build:
        build_native_lib(native_out, ascend_home)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sglang-root", type=Path, default=None)
    parser.add_argument("--sgl-kernel-npu-root", type=Path, default=None)
    parser.add_argument("--skip-native-build", action="store_true")
    parser.add_argument("--native-out", type=Path, default=DEFAULT_NATIVE_OUT)
    parser.add_argument(
        "--ascend-home",
        type=Path,
        default=Path(os.environ.get("ASCEND_TOOLKIT_HOME", "/usr/local/Ascend/ascend-toolkit/latest")),
    )
    args = parser.parse_args(argv)

    sglang_root = args.sglang_root or _locate_package("sglang")
    kernel_root = args.sgl_kernel_npu_root
    if kernel_root is None:
        try:
            kernel_root = _locate_package("sgl_kernel_npu")
        except RuntimeError:
            kernel_root = None

    install(
        sglang_root,
        kernel_root,
        skip_native_build=args.skip_native_build,
        native_out=args.native_out,
        ascend_home=args.ascend_home,
    )
    print(f"installed Ascend HCCL PD & Triton JIT fixes into {sglang_root}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
