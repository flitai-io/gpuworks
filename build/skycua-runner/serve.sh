#!/usr/bin/env bash
set -euo pipefail

# Keep JIT kernel caches in a writable directory so non-root or read-only
# rootfs containers can compile Triton / FlashInfer / Inductor kernels cleanly.
CACHE_ROOT="${SKYCUA_CACHE_DIR:-/tmp/skycua-cache}"
export XDG_CACHE_HOME="${XDG_CACHE_HOME:-${CACHE_ROOT}/xdg}"
export TRITON_CACHE_DIR="${TRITON_CACHE_DIR:-${CACHE_ROOT}/triton}"
export TORCHINDUCTOR_CACHE_DIR="${TORCHINDUCTOR_CACHE_DIR:-${CACHE_ROOT}/inductor}"
export FLASHINFER_WORKSPACE_BASE="${FLASHINFER_WORKSPACE_BASE:-${CACHE_ROOT}/flashinfer}"
export VLLM_CACHE_ROOT="${VLLM_CACHE_ROOT:-${CACHE_ROOT}/vllm}"
mkdir -p "${XDG_CACHE_HOME}" "${TRITON_CACHE_DIR}" "${TORCHINDUCTOR_CACHE_DIR}" "${FLASHINFER_WORKSPACE_BASE}" "${VLLM_CACHE_ROOT}"

export HF_HUB_OFFLINE="${HF_HUB_OFFLINE:-1}"
export TRANSFORMERS_OFFLINE="${TRANSFORMERS_OFFLINE:-1}"
export VLLM_NO_USAGE_STATS="${VLLM_NO_USAGE_STATS:-1}"
export DO_NOT_TRACK="${DO_NOT_TRACK:-1}"

# On T-Head PPU (HGGC) images, initialize PPU SDK / PCCL env if present.
if [ -n "${PPU_SDK:-}" ] && [ -f "${PPU_SDK}/envsetup.sh" ]; then
    set +u
    # shellcheck disable=SC1091
    source "${PPU_SDK}/envsetup.sh"
    if [ -n "${PCCL_PATH:-}" ] && [ -f "${PCCL_PATH}/envsetup.sh" ]; then
        # shellcheck disable=SC1091
        source "${PCCL_PATH}/envsetup.sh"
    fi
    set -u
    export UMD_PLATFORM_TYPE="${UMD_PLATFORM_TYPE:-1}"
    export HGGC_DRIVER_CANDIDATE="${HGGC_DRIVER_CANDIDATE:-UMD}"
fi

exec skycua-serve "$@"
