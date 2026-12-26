#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
python3 "${SCRIPT_DIR}/apply_patches_v034.py"
python3 "${SCRIPT_DIR}/native_kv_offload_patch.py"
