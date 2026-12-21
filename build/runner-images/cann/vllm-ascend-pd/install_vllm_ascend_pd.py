"""Install native CANN HCCL RoCE PD transfer engine support into vLLM-Ascend.

Compiles ``hccl_kv_te.cpp`` into ``/opt/gpuworks/vllm-ascend-pd/libhccl_kv_te.so``
and installs two opt-in anchored edits into ``vllm_ascend``:

1. ``vllm_ascend/distributed/kv_transfer/utils/mooncake_transfer_engine.py``:
   When ``VLLM_ASCEND_PD_HCCL=1`` (pdmode ``vllm-ascend-hccl``),
   ``GlobalTE.get_transfer_engine`` returns ``HcclReadTransferEngine`` instead
   of Mooncake's ``AscendDirectTransport`` (ADXL), avoiding ADXL's 4.38-4.73s
   active-decode / concurrent KV-pull stalls on Ascend 910B4. Inert when unset.

2. ``vllm_ascend/distributed/kv_transfer/kv_p2p/mooncake_connector.py``:
   Guards the top-level ``from mooncake.engine import TransferEngine`` type-only
   import so ``vllm-ascend-hccl`` can run even on images built without
   ``mooncake-transfer-engine-npu``.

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

HERE = Path(__file__).resolve().parent
DEFAULT_NATIVE_OUT = Path("/opt/gpuworks/vllm-ascend-pd/libhccl_kv_te.so")

TE_IMPORT_ANCHOR = """import threading"""
TE_IMPORT_PATCHED = """import os
import threading"""

TE_FACTORY_ANCHOR = """                    if self._initialization_attempted:
                        raise RuntimeError(
                            "TransferEngine initialization previously failed. "
                            "Restart the process before retrying to avoid leaking native resources."
                        )"""

TE_FACTORY_PATCHED = """                    if self._initialization_attempted:
                        raise RuntimeError(
                            "TransferEngine initialization previously failed. "
                            "Restart the process before retrying to avoid leaking native resources."
                        )
                    if os.environ.get("VLLM_ASCEND_PD_HCCL") == "1":
                        from vllm_ascend.distributed.kv_transfer.utils.hccl_roce_transfer_engine import (
                            HcclReadTransferEngine,
                        )

                        self._initialization_attempted = True
                        engine = HcclReadTransferEngine(hostname=hostname, device_name=device_name)
                        self.supports_write_arrays = False
                        self.supports_read_arrays = True
                        if hasattr(self, "initialization_args"):
                            self.initialization_args = (hostname, device_name)
                        self.transfer_engine = engine
                        return self.transfer_engine"""

CONNECTOR_IMPORT_ANCHOR = """from mooncake.engine import TransferEngine  # type: ignore"""
CONNECTOR_IMPORT_PATCHED = """try:
    from mooncake.engine import TransferEngine  # type: ignore
except ImportError:  # pragma: no cover - optional when VLLM_ASCEND_PD_HCCL=1
    TransferEngine = Any  # type: ignore[misc, assignment]"""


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
    vllm_ascend_root: Path,
    *,
    skip_native_build: bool = False,
    native_out: Path = DEFAULT_NATIVE_OUT,
    ascend_home: Path = Path("/usr/local/Ascend/ascend-toolkit/latest"),
) -> None:
    utils_dir = vllm_ascend_root / "distributed" / "kv_transfer" / "utils"
    hccl_mod = utils_dir / "hccl_roce_transfer_engine.py"
    shutil.copyfile(HERE / "hccl_roce_transfer_engine.py", hccl_mod)
    compile(hccl_mod.read_text(encoding="utf-8"), str(hccl_mod), "exec")

    te_path = utils_dir / "mooncake_transfer_engine.py"
    if "import os" not in te_path.read_text(encoding="utf-8"):
        _edit_once(te_path, TE_IMPORT_ANCHOR, TE_IMPORT_PATCHED, "import os\nimport threading")
    _edit_once(te_path, TE_FACTORY_ANCHOR, TE_FACTORY_PATCHED, "VLLM_ASCEND_PD_HCCL")

    conn_path = vllm_ascend_root / "distributed" / "kv_transfer" / "kv_p2p" / "mooncake_connector.py"
    if conn_path.is_file():
        conn_text = conn_path.read_text(encoding="utf-8")
        if CONNECTOR_IMPORT_ANCHOR in conn_text and "optional when VLLM_ASCEND_PD_HCCL=1" not in conn_text:
            _edit_once(
                conn_path,
                CONNECTOR_IMPORT_ANCHOR,
                CONNECTOR_IMPORT_PATCHED,
                "optional when VLLM_ASCEND_PD_HCCL=1",
            )

    if not skip_native_build:
        build_native_lib(native_out, ascend_home)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--vllm-ascend-root", type=Path, default=None)
    parser.add_argument("--skip-native-build", action="store_true")
    parser.add_argument("--native-out", type=Path, default=DEFAULT_NATIVE_OUT)
    parser.add_argument(
        "--ascend-home",
        type=Path,
        default=Path(os.environ.get("ASCEND_TOOLKIT_HOME", "/usr/local/Ascend/ascend-toolkit/latest")),
    )
    args = parser.parse_args(argv)

    vllm_ascend_root = args.vllm_ascend_root or _locate_package("vllm_ascend")
    install(
        vllm_ascend_root,
        skip_native_build=args.skip_native_build,
        native_out=args.native_out,
        ascend_home=args.ascend_home,
    )
    print(f"installed Ascend HCCL PD transfer engine into {vllm_ascend_root}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
