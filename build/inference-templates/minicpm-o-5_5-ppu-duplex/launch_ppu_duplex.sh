#!/bin/bash
set -euo pipefail

MODEL_PATH="${DUPLEX_MODEL_PATH:-/model}"
API_HOST="${DUPLEX_API_HOST:-0.0.0.0}"
API_PORT="${DUPLEX_API_PORT:-8000}"
BACKEND_PORT="${DUPLEX_BACKEND_PORT:-8145}"
READY_FILE="/tmp/fl-duplex-ready.json"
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

rm -f "$READY_FILE"
export DUPLEX_BACKEND_WS="ws://127.0.0.1:${BACKEND_PORT}/v1/duplex"
export DUPLEX_READY_FILE="$READY_FILE"
export SERVED_MODEL_NAME="$SERVED_MODEL"

/work/venv/bin/python3 /work/venv/bin/sglang serve \
  --model-type fl-duplex \
  --model-path "$MODEL_PATH" \
  --host 127.0.0.1 \
  --port "$BACKEND_PORT" \
  --attention-backend triton \
  --max-sessions "${FL_DUPLEX_MAX_SESSIONS:-1}" \
  --graph \
  --greedy \
  --report "$READY_FILE" &
BACKEND_PID=$!

cleanup() {
  kill "$BACKEND_PID" 2>/dev/null || true
}
trap cleanup EXIT TERM INT

exec /work/venv/bin/python3 "$(dirname "$0")/fl_duplex_realtime_bridge.py" \
  --host "$API_HOST" \
  --port "$API_PORT"
