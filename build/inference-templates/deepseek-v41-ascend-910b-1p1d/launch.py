#!/usr/bin/env python3
"""Role-aware vLLM launcher for DeepSeek-V4.1-Flash-1017 Ascend 910B 1P1D.

Translates the platform-assembled `vllm serve` parameter vector (passed after
the container entrypoint by GPUWorks's vLLM adapter) into the asymmetric
PCP8 x TP2 (prefill) and DP8 x TP2 (decode) invocations required on 4 x 8-card
Ascend 910B nodes with vLLM-Ascend v0.32.0rc1.
"""

from __future__ import annotations

import json
import os
from pathlib import Path
import shutil
import sys

TP_SIZE = 2
PREFILL_PCP_SIZE = 8
DECODE_DP_SIZE = 8
DECODE_LOCAL_DP_SIZE = 4

PREFILL_ADDITIONAL_CONFIG = json.dumps(
    {
        "enable_cpu_binding": True,
        "enable_fused_mc2": 0,
        "multistream_overlap_shared_expert": True,
        "enable_flashcomm1": False,
        "enable_shared_expert_dp": True,
    },
    separators=(",", ":"),
)

DECODE_ADDITIONAL_CONFIG = json.dumps(
    {
        "ascend_compilation_config": {
            "enable_npugraph_ex": True,
            "enable_static_kernel": False,
        },
        "enable_cpu_binding": True,
        "enable_fused_mc2": 0,
        "enable_flashcomm1": False,
        "multistream_overlap_shared_expert": True,
        "enable_shared_expert_dp": True,
        "recompute_scheduler_enable": True,
    },
    separators=(",", ":"),
)

# Flags rewritten per role by this launcher.
_VALUE_FLAGS_TO_STRIP = {
    "--tensor-parallel-size",
    "-tp",
    "--distributed-executor-backend",
    "--nnodes",
    "--node-rank",
    "--master-addr",
    "--master-port",
    "--host",
    "--port",
    "--kv-transfer-config",
    "--engram-config",
    "--compilation-config",
    "--additional-config",
    "--max-num-seqs",
    "--max-num-batched-tokens",
    "--gpu-memory-utilization",
    "--limit-mm-per-prompt",
    "--data-parallel-size",
    "--data-parallel-size-local",
    "--data-parallel-address",
    "--data-parallel-rpc-port",
    "--data-parallel-start-rank",
    "--prefill-context-parallel-size",
    "--seed",
    "--block-size",
    "--speculative-config",
}

_BOOL_FLAGS_TO_STRIP = {
    "--headless",
    "--enforce-eager",
    "--swa-bounded-replay",
    "--no-swa-bounded-replay",
    "--no-data-parallel-hybrid-lb",
    "--enable-expert-parallel",
    "--enable-prefix-caching",
}


def _split_flag(token: str) -> tuple[str, str | None]:
    if token.startswith("-") and "=" in token:
        flag, value = token.split("=", 1)
        return flag, value
    return token, None


def resolve_vllm_binary() -> str:
    """Locate the container's vllm wrapper without relying solely on PATH."""
    candidates = [
        Path(sys.executable).resolve().parent / "vllm",
        Path(sys.base_prefix) / "bin" / "vllm",
        Path("/usr/local/bin/vllm"),
    ]
    for candidate in candidates:
        if candidate.is_file() and os.access(candidate, os.X_OK):
            return str(candidate)
    found = shutil.which("vllm")
    if found:
        return found
    raise RuntimeError("unable to locate executable vllm binary")


def build_vllm_argv(raw_args: list[str], vllm_bin: str | None = None) -> list[str]:
    """Translate GPUWorks vLLM parameters into role-specific `vllm serve` argv."""
    if not raw_args:
        raise ValueError("expected model path and vLLM arguments from platform")

    model_path = raw_args[0]
    if model_path.startswith("-"):
        raise ValueError(f"expected positional model path first, got {model_path!r}")

    extracted: dict[str, str] = {}
    headless = False
    passthrough: list[str] = []

    i = 1
    n = len(raw_args)
    while i < n:
        tok = raw_args[i]
        flag, inline_val = _split_flag(tok)
        if flag in _BOOL_FLAGS_TO_STRIP:
            if flag == "--headless":
                headless = True
            i += 1
            continue
        if flag in _VALUE_FLAGS_TO_STRIP:
            if inline_val is not None:
                val = inline_val
                i += 1
            else:
                if i + 1 >= n:
                    raise ValueError(f"flag {flag} missing value")
                val = raw_args[i + 1]
                i += 2
            extracted[flag] = val
            continue
        passthrough.append(tok)
        i += 1

    nnodes = extracted.get("--nnodes", "")
    node_rank = extracted.get("--node-rank", "")
    master_addr = extracted.get("--master-addr", "")
    master_port = extracted.get("--master-port", "")
    if nnodes != "2" or node_rank not in ("0", "1"):
        raise ValueError(
            f"expected 2-node role launch with --nnodes 2 and --node-rank 0|1, "
            f"got nnodes={nnodes!r} node_rank={node_rank!r}"
        )
    if not master_addr or not master_port:
        raise ValueError("missing --master-addr or --master-port for multi-node role")

    expected_headless = node_rank == "1"
    if headless != expected_headless:
        raise ValueError(
            f"expected leader rank 0 (non-headless) or follower rank 1 (headless), "
            f"got node_rank={node_rank!r} headless={headless!r}"
        )

    kv_raw = extracted.get("--kv-transfer-config", "")
    if not kv_raw:
        raise ValueError("missing --kv-transfer-config from PD launch")
    try:
        kv_in = json.loads(kv_raw)
    except json.JSONDecodeError as exc:
        raise ValueError(f"invalid --kv-transfer-config JSON: {exc}") from exc

    kv_role = kv_in.get("kv_role", "")
    kv_port = str(kv_in.get("kv_port", "")).strip()
    if kv_role not in ("kv_producer", "kv_consumer"):
        raise ValueError(f"unexpected kv_role {kv_role!r}; expected kv_producer or kv_consumer")
    if not kv_port:
        raise ValueError("missing kv_port in --kv-transfer-config")

    role_args: list[str] = []
    if headless:
        role_args.append("--headless")
    else:
        host = extracted.get("--host", "127.0.0.1")
        port = extracted.get("--port", "")
        if not port:
            raise ValueError("missing --port on leader rank")
        role_args.extend(["--host", host, "--port", port])

    if kv_role == "kv_producer":
        role_args.extend(
            [
                "--nnodes",
                nnodes,
                "--node-rank",
                node_rank,
                "--master-addr",
                master_addr,
                "--master-port",
                master_port,
                "--data-parallel-size",
                "1",
                "--prefill-context-parallel-size",
                str(PREFILL_PCP_SIZE),
                "--max-num-seqs",
                "8",
                "--max-num-batched-tokens",
                "8192",
                "--enforce-eager",
                "--swa-bounded-replay",
                "--gpu-memory-utilization",
                "0.95",
                "--limit-mm-per-prompt",
                '{"image":0}',
                "--engram-config",
                '{"cpu_offload":true,"dp_shared_memory":false,"use_thp":true}',
                "--additional-config",
                PREFILL_ADDITIONAL_CONFIG,
            ]
        )
    else:
        role_args.extend(
            [
                "--data-parallel-size",
                str(DECODE_DP_SIZE),
                "--data-parallel-size-local",
                str(DECODE_LOCAL_DP_SIZE),
                "--data-parallel-address",
                master_addr,
                "--data-parallel-rpc-port",
                master_port,
                "--no-data-parallel-hybrid-lb",
                "--max-num-seqs",
                "72",
                "--max-num-batched-tokens",
                "512",
                "--gpu-memory-utilization",
                "0.92",
                "--engram-config",
                '{"cpu_offload":true,"dp_shared_memory":true}',
                "--compilation-config",
                '{"cudagraph_mode":"FULL_DECODE_ONLY"}',
                "--additional-config",
                DECODE_ADDITIONAL_CONFIG,
            ]
        )
        if headless:
            role_args.extend(["--data-parallel-start-rank", str(DECODE_LOCAL_DP_SIZE)])

    kv_cfg = json.dumps(
        {
            "kv_connector": "MooncakeHybridConnector",
            "kv_role": kv_role,
            "kv_port": kv_port,
            "kv_connector_extra_config": {
                "prefill": {"dp_size": 1, "tp_size": TP_SIZE},
                "decode": {"dp_size": DECODE_DP_SIZE, "tp_size": TP_SIZE},
            },
        },
        separators=(",", ":"),
    )

    binary = vllm_bin or resolve_vllm_binary()
    return [
        binary,
        "serve",
        model_path,
        *passthrough,
        "--seed",
        "1024",
        "--block-size",
        "128",
        "--tensor-parallel-size",
        str(TP_SIZE),
        "--enable-expert-parallel",
        "--enable-prefix-caching",
        "--speculative-config",
        '{"num_speculative_tokens":5,"method":"dspark"}',
        "--kv-transfer-config",
        kv_cfg,
        *role_args,
    ]


def ensure_cache_dirs(env: dict[str, str] | None = None) -> None:
    target_env = os.environ if env is None else env
    defaults = {
        "XDG_CACHE_HOME": "/tmp/xdg-cache",
        "XDG_CONFIG_HOME": "/tmp/xdg-config",
        "VLLM_CACHE_ROOT": "/tmp/vllm-cache",
    }
    for key, fallback in defaults.items():
        path = target_env.setdefault(key, fallback)
        Path(path).mkdir(parents=True, exist_ok=True)


def main(argv: list[str] | None = None) -> int:
    ensure_cache_dirs()
    cmd = build_vllm_argv(sys.argv[1:] if argv is None else argv)
    os.execv(cmd[0], cmd)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
