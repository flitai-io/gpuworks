#!/usr/bin/env python3
"""Idempotent, strict (-F0) installer for vLLM-Ascend (v0.32.0rc1 & v0.34.0rc1) long-context & KV-offload fixes.

Installs:
  1. General Python V5 runtime hook via a .pth hook (`gpuworks_vllm_ascend_general_v4.pth`
     importing `gpuworks_vllm_ascend_general_v4.py`, which cannot be shadowed by an earlier
     `sitecustomize.py` on `sys.path`).
  2. Optional AscendC kernel strict (-F0) patching, rebuild & install (`--ascendc`) for:
     - VllmAscendQuantLightningIndexerV2  (QLI v8, arch22 — auto-selects exact -F0 patch
       for v0.32.0rc1 or v0.34.0rc1)
     - FusedQuantLightningIndexerManage   (FQLIM v1 Stage 3b, normal + _relocatable —
       applies cleanly with -F0 on both v0.32.0rc1 and v0.34.0rc1)
     - HcPost                             (HC=4 specialization: depth-2 double buffering,
       Muls+Axpy FMA, 64-token chunked coefficient loads; applied when present in workspace)
     - RmsNormDynamicQuant                (Normal kernel fast path: depth-2 queues within
       same UB budget, pre-fused FP32 gamma*smooth1, batched reductions, 3-stage pipeline;
       applied when present in workspace)
"""
from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sysconfig
import tempfile

FIX_DIR = Path(__file__).resolve().parent
PTH_FILENAME = "gpuworks_vllm_ascend_general_v4.pth"
PTH_LINE = "import gpuworks_vllm_ascend_general_v4\n"

QLI_V8_V032_PATCH = FIX_DIR / "ascendc_qli_v8" / "ascendc_qli_v8_v032.patch"
QLI_V8_V034_PATCH = FIX_DIR / "ascendc_qli_v8" / "ascendc_qli_v8_v034.patch"
QLI_PATCH = QLI_V8_V032_PATCH
QLI_PATCHES = (QLI_V8_V032_PATCH, QLI_V8_V034_PATCH)
FQLIM_PATCH = FIX_DIR / "ascendc_fqlim_v1" / "ascendc_fqlim_v1.patch"
HC_POST_PATCH = FIX_DIR / "ascendc_hc_post_v1" / "ascendc_hc_post_v1.patch"
RMS_NORM_DQ_PATCH = FIX_DIR / "ascendc_rms_norm_dq_v1" / "ascendc_rms_norm_dq_v1.patch"

QLI_HEADERS = [
    "quant_lightning_indexer_v2_common_arch22.h",
    "quant_lightning_indexer_v2_kernel_arch22.h",
    "quant_lightning_indexer_v2_service_cube_arch22.h",
    "quant_lightning_indexer_v2_service_vector_arch22.h",
]

FQLIM_HEADERS = [
    "fused_quant_lightning_indexer_manage_union.h",
    "fused_quant_lightning_indexer_manage_service_cube.h",
]

HC_POST_HEADERS = [
    "hc_post_d_split.h",
]

RMS_NORM_DQ_HEADERS = [
    "rms_norm_dynamic_quant_normal_kernel.h",
]


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(65536), b""):
            h.update(chunk)
    return h.hexdigest()


def install_python_hook(site_packages: Path, dry_run: bool = False) -> dict:
    src = FIX_DIR / "sitecustomize_general_v4.py"
    if not src.is_file():
        raise FileNotFoundError(f"Missing {src}")
    helper_src = FIX_DIR / "hybrid_native_kv_offload.py"
    if not helper_src.is_file():
        raise FileNotFoundError(f"Missing {helper_src}")

    mod_dst = site_packages / "gpuworks_vllm_ascend_general_v4.py"
    helper_dst = site_packages / "gpuworks_vllm_ascend_hybrid_native_kv_offload.py"
    pth_dst = site_packages / PTH_FILENAME

    existing_pth = pth_dst.read_text(encoding="utf-8") if pth_dst.is_file() else ""
    wrote_pth = existing_pth != PTH_LINE

    if not dry_run:
        site_packages.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, mod_dst)
        shutil.copy2(helper_src, helper_dst)
        if wrote_pth:
            pth_dst.write_text(PTH_LINE, encoding="utf-8")

    return {
        "module": str(mod_dst),
        "module_sha256": sha256_file(src),
        "helper_module": str(helper_dst),
        "helper_module_sha256": sha256_file(helper_src),
        "pth": str(pth_dst),
        "pth_updated": wrote_pth,
    }


def apply_strict_patch(workspace: Path, patch_path: Path, dry_run: bool = False) -> dict:
    """Apply a unified diff strictly with `patch -p1 -F0 --force` (zero fuzz), idempotently.

    Uses `--force` (never `--batch`): GNU patch with `--batch --reverse` prints
    'Unreversed patch detected! Ignoring -R.' and exits 0 on an unpatched tree,
    whereas `--force` strictly honors the requested direction.
    """
    if not patch_path.is_file():
        raise FileNotFoundError(f"Missing patch file: {patch_path}")
    if not workspace.is_dir():
        raise FileNotFoundError(f"Missing vllm-ascend workspace directory: {workspace}")

    patch_bytes = patch_path.read_bytes()

    # 1. Verify strict forward dry-run with zero fuzz and --force
    fwd_dry = subprocess.run(
        ["patch", "-p1", "-F0", "--force", "--dry-run"],
        cwd=str(workspace),
        input=patch_bytes,
        capture_output=True,
    )
    if fwd_dry.returncode == 0:
        if not dry_run:
            fwd = subprocess.run(
                ["patch", "-p1", "-F0", "--force", "--no-backup-if-mismatch"],
                cwd=str(workspace),
                input=patch_bytes,
                capture_output=True,
            )
            if fwd.returncode != 0:
                detail = (fwd.stdout + fwd.stderr).decode("utf-8", errors="replace")
                raise RuntimeError(f"Strict -F0 patch apply failed for {patch_path.name} in {workspace}:\n{detail}")
        return {"patch": patch_path.name, "sha256": sha256_file(patch_path), "status": "applied"}

    # 2. Forward did not apply: accept ONLY if strictly reversible with --force --reverse -F0
    rev = subprocess.run(
        ["patch", "-p1", "-F0", "--force", "--reverse", "--dry-run"],
        cwd=str(workspace),
        input=patch_bytes,
        capture_output=True,
    )
    if rev.returncode == 0:
        return {"patch": patch_path.name, "sha256": sha256_file(patch_path), "status": "already_applied"}

    detail = (fwd_dry.stdout + fwd_dry.stderr).decode("utf-8", errors="replace")
    raise RuntimeError(f"Strict -F0 dry-run failed for {patch_path.name} in {workspace}:\n{detail}")


def apply_strict_patch_candidates(workspace: Path, patch_paths: tuple[Path, ...] | list[Path], dry_run: bool = False) -> dict:
    """Select and apply the single exact `-F0 --force` matching patch from `patch_paths`.

    Checks forward `-F0 --force --dry-run` across all candidates first, then reverse
    `-F0 --force --reverse --dry-run` for idempotency. Raises RuntimeError if no candidate
    matches cleanly with zero fuzz.
    """
    if not workspace.is_dir():
        raise FileNotFoundError(f"Missing vllm-ascend workspace directory: {workspace}")
    if not patch_paths:
        raise ValueError("patch_paths must be non-empty")
    for p in patch_paths:
        if not p.is_file():
            raise FileNotFoundError(f"Missing patch file: {p}")

    errors: list[str] = []
    # 1. Try forward zero-fuzz dry-run
    for patch_path in patch_paths:
        patch_bytes = patch_path.read_bytes()
        fwd_dry = subprocess.run(
            ["patch", "-p1", "-F0", "--force", "--dry-run"],
            cwd=str(workspace),
            input=patch_bytes,
            capture_output=True,
        )
        if fwd_dry.returncode == 0:
            if not dry_run:
                fwd = subprocess.run(
                    ["patch", "-p1", "-F0", "--force", "--no-backup-if-mismatch"],
                    cwd=str(workspace),
                    input=patch_bytes,
                    capture_output=True,
                )
                if fwd.returncode != 0:
                    detail = (fwd.stdout + fwd.stderr).decode("utf-8", errors="replace")
                    raise RuntimeError(f"Strict -F0 patch apply failed for {patch_path.name} in {workspace}:\n{detail}")
            return {"patch": patch_path.name, "sha256": sha256_file(patch_path), "status": "applied"}
        errors.append(f"[{patch_path.name}] {(fwd_dry.stdout + fwd_dry.stderr).decode('utf-8', errors='replace').strip()}")

    # 2. Check reverse zero-fuzz dry-run for idempotency
    for patch_path in patch_paths:
        patch_bytes = patch_path.read_bytes()
        rev = subprocess.run(
            ["patch", "-p1", "-F0", "--force", "--reverse", "--dry-run"],
            cwd=str(workspace),
            input=patch_bytes,
            capture_output=True,
        )
        if rev.returncode == 0:
            return {"patch": patch_path.name, "sha256": sha256_file(patch_path), "status": "already_applied"}

    raise RuntimeError(
        f"No candidate patch matched cleanly with strict -F0 in {workspace}:\n" + "\n".join(errors)
    )


def _sync_patched_headers(src_dir: Path, dst_dir: Path, filenames: list[str], dry_run: bool) -> list[dict]:
    if not src_dir.is_dir():
        raise FileNotFoundError(f"Expected patched AscendC source directory not found: {src_dir}")
    if not dst_dir.is_dir():
        raise FileNotFoundError(f"Expected CANN build source directory not found: {dst_dir}")
    records = []
    for fn in filenames:
        src = src_dir / fn
        if not src.is_file():
            raise FileNotFoundError(f"Expected patched AscendC header not found: {src}")
        dst = dst_dir / fn
        if not dry_run:
            shutil.copy2(src, dst)
        records.append({"header": fn, "dst": str(dst), "sha256": sha256_file(src)})
    return records


def _run_opc_build(gen_dir: Path, build_custom: Path, sh_glob: str, py_entry: Path, out_dir: Path, dry_run: bool) -> list[str]:
    if not gen_dir.is_dir():
        raise FileNotFoundError(f"CANN binary gen directory not found: {gen_dir}")
    if not py_entry.is_file():
        raise FileNotFoundError(f"CANN op python entry not found: {py_entry}")
    scripts = sorted(gen_dir.glob(sh_glob))
    if not scripts:
        raise FileNotFoundError(f"No build scripts matching {sh_glob} in {gen_dir}")
    env = os.environ.copy()
    env.update(
        {
            "HI_PYTHON": "python3",
            "TILINGKEY_PAR_COMPILE": "1",
            "BIN_FILENAME_HASHED": "1",
            "ASCEND_CUSTOM_OPP_PATH": str(build_custom),
        }
    )
    cmds = [["bash", str(sh), str(py_entry), str(out_dir)] for sh in scripts]
    ran = [" ".join(cmd) for cmd in cmds]
    if not dry_run:
        max_jobs_raw = os.environ.get("GPUWORKS_OPC_JOBS", "").strip()
        if max_jobs_raw:
            try:
                max_jobs = int(max_jobs_raw)
            except ValueError as exc:
                raise ValueError(f"Invalid GPUWORKS_OPC_JOBS={max_jobs_raw!r}: must be a positive integer") from exc
            if max_jobs < 1:
                raise ValueError(f"Invalid GPUWORKS_OPC_JOBS={max_jobs_raw!r}: must be >= 1")
        else:
            max_jobs = min(os.cpu_count() or 4, 8)
        workers = min(len(cmds), max(1, max_jobs))
        if workers <= 1:
            for cmd in cmds:
                subprocess.run(cmd, cwd=str(gen_dir), env=env, check=True)
        else:
            def _run_one(cmd: list[str]) -> None:
                subprocess.run(cmd, cwd=str(gen_dir), env=env, check=True)

            with ThreadPoolExecutor(max_workers=workers) as ex:
                list(ex.map(_run_one, cmds))
    return ran


def _install_optional_ascendc_op(
    *,
    workspace: Path,
    csrc_kernel_dir: Path,
    build_root: Path,
    gen_dir: Path,
    build_custom: Path,
    opp_kernel_root: Path,
    tmp_root: Path,
    op_name: str,
    py_name: str,
    sh_glob: str,
    patch_path: Path,
    headers: list[str],
    dry_run: bool,
) -> dict:
    present_headers = [h for h in headers if (csrc_kernel_dir / h).is_file()]
    missing_headers = [h for h in headers if not (csrc_kernel_dir / h).is_file()]
    py_entry = build_root / "src" / op_name / py_name
    py_present = py_entry.is_file()
    scripts_present = gen_dir.is_dir() and bool(list(gen_dir.glob(sh_glob)))
    if not present_headers and not py_present and not scripts_present:
        return {
            "op": op_name,
            "patch": {"patch": patch_path.name, "sha256": sha256_file(patch_path), "status": "not_present_in_workspace"},
            "headers": [],
            "cmds": [],
            "installed_binaries": [],
        }
    if missing_headers or not py_present or not scripts_present:
        missing_parts: list[str] = []
        if missing_headers:
            missing_parts.append(f"headers={missing_headers} under {csrc_kernel_dir}")
        if not py_present:
            missing_parts.append(f"py_entry={py_entry}")
        if not scripts_present:
            missing_parts.append(f"scripts={sh_glob} under {gen_dir}")
        raise FileNotFoundError(
            f"Partial AscendC workspace/build layout detected for optional op {op_name} "
            f"(refusing to silently skip): missing {', '.join(missing_parts)}"
        )

    patch_rec = apply_strict_patch(workspace, patch_path, dry_run=dry_run)
    synced = _sync_patched_headers(
        csrc_kernel_dir,
        build_root / "src" / op_name / "op_kernel",
        headers,
        dry_run=dry_run,
    )
    out_dir = tmp_root / op_name
    out_dir.mkdir(exist_ok=True)
    cmds = _run_opc_build(gen_dir, build_custom, sh_glob, py_entry, out_dir, dry_run)
    installed: list[str] = []
    if not dry_run:
        dst_dir = opp_kernel_root / op_name
        if not dst_dir.is_dir():
            raise FileNotFoundError(f"Expected installed OPP kernel directory not found: {dst_dir}")
        op_arts = [p for p in sorted(out_dir.glob("*")) if p.suffix in (".o", ".json")]
        if not op_arts:
            raise RuntimeError(f"opc produced zero .o/.json artifacts for {op_name}")
        for art in op_arts:
            shutil.copy2(art, dst_dir / art.name)
            installed.append(str(dst_dir / art.name))
    return {
        "op": op_name,
        "patch": patch_rec,
        "headers": synced,
        "cmds": cmds,
        "installed_binaries": installed,
    }


def install_ascendc_kernels(workspace: Path, dry_run: bool = False) -> dict:
    csrc = workspace / "csrc"
    build_root = csrc / "build" / "binary" / "ascend910b"
    gen_dir = build_root / "gen"
    build_custom = csrc / "build" / "custom"
    opp_kernel_root = (
        workspace
        / "vllm_ascend"
        / "_cann_ops_custom"
        / "vendors"
        / "custom_transformer"
        / "op_impl"
        / "ai_core"
        / "tbe"
        / "kernel"
        / "ascend910b"
    )

    qli_patch_rec = apply_strict_patch_candidates(workspace, QLI_PATCHES, dry_run=dry_run)
    fqlim_patch_rec = apply_strict_patch(workspace, FQLIM_PATCH, dry_run=dry_run)

    qli_synced = _sync_patched_headers(
        csrc / "attention" / "quant_lightning_indexer_v2" / "op_kernel" / "arch22",
        build_root / "src" / "vllm_ascend_quant_lightning_indexer_v2" / "op_kernel" / "arch22",
        QLI_HEADERS,
        dry_run=dry_run,
    )
    fqlim_synced = _sync_patched_headers(
        csrc / "attention" / "fused_quant_lightning_indexer_manage" / "op_kernel",
        build_root / "src" / "fused_quant_lightning_indexer_manage" / "op_kernel",
        FQLIM_HEADERS,
        dry_run=dry_run,
    )

    installed_bins: list[str] = []
    with tempfile.TemporaryDirectory(prefix="gpuworks_ascendc_") as tmp_root:
        qli_out = Path(tmp_root) / "qli_v8"
        fqlim_out = Path(tmp_root) / "fqlim_v1"
        qli_out.mkdir()
        fqlim_out.mkdir()

        qli_cmds = _run_opc_build(
            gen_dir,
            build_custom,
            "VllmAscendQuantLightningIndexerV2-*.sh",
            build_root / "src" / "vllm_ascend_quant_lightning_indexer_v2" / "VllmAscendQuantLightningIndexerV2.py",
            qli_out,
            dry_run,
        )
        fqlim_cmds = _run_opc_build(
            gen_dir,
            build_custom,
            "FusedQuantLightningIndexerManage-*.sh",
            build_root / "src" / "fused_quant_lightning_indexer_manage" / "FusedQuantLightningIndexerManage.py",
            fqlim_out,
            dry_run,
        )

        if not dry_run:
            for out_dir, op_name in (
                (qli_out, "vllm_ascend_quant_lightning_indexer_v2"),
                (fqlim_out, "fused_quant_lightning_indexer_manage"),
            ):
                dst_dir = opp_kernel_root / op_name
                if not dst_dir.is_dir():
                    raise FileNotFoundError(f"Expected installed OPP kernel directory not found: {dst_dir}")
                op_arts = [p for p in sorted(out_dir.glob("*")) if p.suffix in (".o", ".json")]
                if not op_arts:
                    raise RuntimeError(f"opc produced zero .o/.json artifacts for {op_name}")
                for art in op_arts:
                    shutil.copy2(art, dst_dir / art.name)
                    installed_bins.append(str(dst_dir / art.name))

        hc_post_rec = _install_optional_ascendc_op(
            workspace=workspace,
            csrc_kernel_dir=csrc / "moe" / "hc_post" / "op_kernel",
            build_root=build_root,
            gen_dir=gen_dir,
            build_custom=build_custom,
            opp_kernel_root=opp_kernel_root,
            tmp_root=Path(tmp_root),
            op_name="hc_post",
            py_name="HcPost.py",
            sh_glob="HcPost-*.sh",
            patch_path=HC_POST_PATCH,
            headers=HC_POST_HEADERS,
            dry_run=dry_run,
        )
        rms_dq_rec = _install_optional_ascendc_op(
            workspace=workspace,
            csrc_kernel_dir=csrc / "attention" / "rms_norm_dynamic_quant" / "op_kernel",
            build_root=build_root,
            gen_dir=gen_dir,
            build_custom=build_custom,
            opp_kernel_root=opp_kernel_root,
            tmp_root=Path(tmp_root),
            op_name="rms_norm_dynamic_quant",
            py_name="RmsNormDynamicQuant.py",
            sh_glob="RmsNormDynamicQuant-*.sh",
            patch_path=RMS_NORM_DQ_PATCH,
            headers=RMS_NORM_DQ_HEADERS,
            dry_run=dry_run,
        )
        installed_bins.extend(hc_post_rec["installed_binaries"])
        installed_bins.extend(rms_dq_rec["installed_binaries"])

    return {
        "patches": [qli_patch_rec, fqlim_patch_rec, hc_post_rec["patch"], rms_dq_rec["patch"]],
        "qli_headers": qli_synced,
        "fqlim_headers": fqlim_synced,
        "hc_post_headers": hc_post_rec["headers"],
        "rms_norm_dq_headers": rms_dq_rec["headers"],
        "qli_cmds": qli_cmds,
        "fqlim_cmds": fqlim_cmds,
        "hc_post_cmds": hc_post_rec["cmds"],
        "rms_norm_dq_cmds": rms_dq_rec["cmds"],
        "installed_binaries": installed_bins,
    }


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Install vLLM-Ascend (v0.32.0rc1 & v0.34.0rc1) long-context & KV-offload fixes")
    ap.add_argument(
        "--site-packages",
        type=Path,
        default=Path(sysconfig.get_paths()["purelib"]),
        help="Target Python site-packages directory",
    )
    ap.add_argument(
        "--vllm-ascend-root",
        type=Path,
        default=Path("/vllm-workspace/vllm-ascend"),
        help="Path to vllm-ascend checkout with CANN build tree",
    )
    ap.add_argument(
        "--manifest",
        type=Path,
        default=Path("/opt/gpuworks/vllm-ascend-longctx-fixes.json"),
        help="Output JSON manifest path",
    )
    ap.add_argument("--python-only", action="store_true", help="Install only the Python V4 .pth hook")
    ap.add_argument("--ascendc", action="store_true", help="Also apply -F0 AscendC patches and rebuild kernels")
    ap.add_argument("--dry-run", action="store_true", help="Validate sources/patches and print actions without writing")
    args = ap.parse_args(argv)

    result = {"python_v4": install_python_hook(args.site_packages, dry_run=args.dry_run)}
    if args.ascendc and not args.python_only:
        result["ascendc"] = install_ascendc_kernels(args.vllm_ascend_root, dry_run=args.dry_run)

    if not args.dry_run and args.manifest:
        args.manifest.parent.mkdir(parents=True, exist_ok=True)
        args.manifest.write_text(json.dumps(result, indent=2, sort_keys=True) + "\n", encoding="utf-8")

    print(json.dumps(result, indent=2, sort_keys=True))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
