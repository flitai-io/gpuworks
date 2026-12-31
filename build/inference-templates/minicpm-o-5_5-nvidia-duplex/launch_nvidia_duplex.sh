#!/bin/bash
set -euo pipefail

MODEL_PATH="${DUPLEX_MODEL_PATH:-/model}"
API_HOST="${DUPLEX_API_HOST:-0.0.0.0}"
API_PORT="${DUPLEX_API_PORT:-8000}"
BACKEND_PORT="${DUPLEX_BACKEND_PORT:-18145}"
READY_DIR="/tmp/fl-run"
READY_FILE="${READY_DIR}/ready.json"
SERVED_MODEL="${SERVED_MODEL_NAME:-MiniCPM-o-5_5}"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --model) MODEL_PATH="$2"; shift 2 ;;
    --host) API_HOST="$2"; shift 2 ;;
    --port) API_PORT="$2"; shift 2 ;;
    --served-model-name) SERVED_MODEL="$2"; shift 2 ;;
    *) shift ;;
  esac
done

mkdir -p "$READY_DIR" /tmp/inductor-cache /tmp/triton-cache
rm -f "$READY_FILE"

export PYTORCH_CUDA_ALLOC_CONF="${PYTORCH_CUDA_ALLOC_CONF:-expandable_segments:True}"
export HF_HUB_OFFLINE="${HF_HUB_OFFLINE:-1}"
export TRANSFORMERS_OFFLINE="${TRANSFORMERS_OFFLINE:-1}"
export TORCHINDUCTOR_CACHE_DIR="${TORCHINDUCTOR_CACHE_DIR:-/tmp/inductor-cache}"
export TRITON_CACHE_DIR="${TRITON_CACHE_DIR:-/tmp/triton-cache}"

/work/venv/bin/sglang serve \
  --model-type fl-duplex \
  --model-path "$MODEL_PATH" \
  --host 127.0.0.1 \
  --port "$BACKEND_PORT" \
  --attention-backend triton \
  --max-sessions "${FL_DUPLEX_MAX_SESSIONS:-4}" \
  --graph \
  --greedy \
  --seed "${FL_DUPLEX_SEED:-41}" \
  --served-model-name "$SERVED_MODEL" \
  --report "$READY_FILE" &
BACKEND_PID=$!

cleanup() {
  kill "$BACKEND_PID" 2>/dev/null || true
}
trap cleanup EXIT TERM INT

exec /work/venv/bin/python3 "$(dirname "$0")/nv_realtime_shim.py" \
  --host "$API_HOST" \
  --port "$API_PORT" \
  --backend-ws "ws://127.0.0.1:${BACKEND_PORT}/v1/realtime" \
  --ready-file "$READY_FILE" \
  --served-model-name "$SERVED_MODEL"
