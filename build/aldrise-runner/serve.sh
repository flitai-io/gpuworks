#!/usr/bin/env bash
# Launcher for ALDRISE Engine 8.3 (Qwen4-35B-A3B, one GB10).
#   serve.sh MODEL_DIR CAL_DIR HOST PORT SERVED_NAME [extra q4_engine flags...]
# Same engine flags and decode policy as the release's
# scripts/start_aldrise_v82_native.sh, run in the foreground: the container exits
# when either process does. Policy variables keep the upstream names and defaults:
#   KV_DTYPE=fp8|bf16  MOE_DECODE_TOPK=12|8  MOE_DECODE_THINKING_ONLY=0|1
#   DENSE_KEEP_OUT=0..5  HOT32K=1|0  MAX_CTX=1048576  MAX_BATCH=8
set -euo pipefail
fail() { echo "aldrise-serve: $*" >&2; exit 1; }
(($# >= 5)) || fail "usage: serve.sh MODEL_DIR CAL_DIR HOST PORT SERVED_NAME [engine flags]"
model=$1 cal=$(realpath -m -- "$2") host=$3 port=$4 served=$5; shift 5
home=/opt/aldrise
w13=q4_qtip_w13_osaq295_tp1.bin w2=q4_qtip_w2_osaq295_tp1.bin
kv=${KV_DTYPE:-fp8}
case $kv in
  bf16) mirror=${MIRROR:-1} ;;
  fp8) mirror=${MIRROR:-0}; [[ $mirror == 0 ]] || fail "MIRROR=1 requires KV_DTYPE=bf16" ;;
  *) fail "KV_DTYPE must be bf16 or fp8" ;;
esac
topk=${MOE_DECODE_TOPK:-12}
[[ $topk == 8 || $topk == 12 ]] || fail "MOE_DECODE_TOPK must be 8 or 12"
think_only=${MOE_DECODE_THINKING_ONLY:-$((topk == 12))}
hot32k=${HOT32K:-1} keep_out=${DENSE_KEEP_OUT:-0}
max_ctx=${MAX_CTX:-1048576} max_batch=${MAX_BATCH:-8}

cpp=$cal/aldrise_q4_dspark24_v20_deep_98k_q3
web=$cal/aldrise_q4_dspark24_v20_webpy_98k_q3
text=$cal/aldrise_q4_dspark24_v20_think_98k_q3
go=$cal/aldrise_q4_dspark24_v20_go_98k_q3
for f in q4_ple_4bit_tp1.bin q4_dense_qtip_allk7_tp1.bin q4_lt_algos_sm121.bin \
         q4_lm_cert_pca32.bin q4_slot_sam_corpus_v4_clean.ssam3 "$w13" "$w2"; do
  [[ -s $cal/$f ]] || fail "missing sidecar $cal/$f"
done
((hot32k == 0)) || [[ -s $cal/vocab_q4_32768_hot.bin ]] || fail "missing sidecar $cal/vocab_q4_32768_hot.bin"
[[ -s $model/model.safetensors.index.json ]] || fail "missing checkpoint index in $model"

runtime=$(mktemp -d /dev/shm/aldrise.XXXXXXXX)
sock=$runtime/engine.sock engine='' http=''
trap 'kill $engine $http 2>/dev/null || true; wait || true; rm -rf "$runtime"' EXIT
trap 'exit 143' TERM INT
cp "$cal/q4_lt_algos_sm121.bin" "$runtime/"
sed -e "s|/release/|$cal/|g" "$home/unified_decode.env" > "$runtime/engine.env"
# Q4_* variables set on the container win over the release defaults.
mapfile -t overrides < <(env | grep -E '^Q4_[A-Za-z0-9_]+=' || true)

# The release pins both processes to the ten performance cores of the GB10.
pin=()
if (($(nproc --all) >= 20)) && taskset -c 5-9,15-19 true 2>/dev/null; then pin=(taskset -c 5-9,15-19); fi

policy=(--moe-decode-topk "$topk" --prefix-cache --kv-dtype "$kv" --dense-qtip-keep-out "$keep_out"
  --lm-cert-pca32 "$cal/q4_lm_cert_pca32.bin" --v8-tree-fill 1 --draft-temp-cap 0.55
  --no-auto-0tv --temp 0 --dspark16-dir "$cpp" --dspark-2pass 0
  --dspark-pool "cpp=$cpp,web=$web,py=$web,prose=$text,go=$go" --tree-m 16
  --sam-graft-min-match 3 --template-sam-bypass-run 10 --template-sam-bypass-m 24)
if ((think_only)); then policy+=(--moe-decode-thinking-only); fi
if ((hot32k)); then policy+=(--lm-pass1-1bit --lm-hot-vocab "$cal/vocab_q4_32768_hot.bin"); fi
echo "aldrise-serve: KV=$kv mirror=$mirror topk=$topk thinking_only=$think_only keep_out=$keep_out hot32k=$hot32k ctx=$max_ctx batch=$max_batch"

(
  set -a
  # shellcheck disable=SC1091
  source "$runtime/engine.env"
  Q4_RC20_FP8_QSA=$mirror
  for v in "${overrides[@]}"; do export "${v?}"; done
  Q4_W82_FUSED_SHORTLIST=${Q4_W82_FUSED_SHORTLIST:-1}
  set +a
  exec "${pin[@]}" "$home/engine/q4_engine" \
    --model "$model" --cache-dir "$runtime" --tp 1 --threads 10 \
    --max-ctx "$max_ctx" --max-batch "$max_batch" --prefill-chunk 8192 \
    --dense-mode fp8 --no-qtip-short-prefill --dense-qtip "$cal/q4_dense_qtip_allk7_tp1.bin" \
    --gdn-treewy \
    --ple-4bit "$cal/q4_ple_4bit_tp1.bin" --disagg-nvfp4-prefill --moe-qtip-safe25b \
    --moe-qtip-w13 "$cal/$w13" --moe-qtip-w2 "$cal/$w2" \
    --judge-max-bridges 0 --l2-pin --cuda-graph --rsm standard \
    --batch-ecap "${BATCH_ECAP:-36}" --batch-ecap-outer "${BATCH_ECAP_OUTER:-4}" \
    --dspark16-3bit --dspark-bs 24 --tree-mode dtfork \
    --sam-lib "$home/engine/libdual_sam_v2.so" --sam-bypass-m 160 --sam-min-match 9 \
    --template-sam-corpus "$cal/q4_slot_sam_corpus_v4_clean.ssam3" \
    "${policy[@]}" "$@" --ipc-sock "$sock"
) &
engine=$!
# Reading 70 GB of weights from a cold disk takes minutes.
for ((n = 0; n < 1500; n++)); do
  kill -0 "$engine" 2>/dev/null || fail "engine exited during load"
  [[ -S $sock ]] && break
  sleep 1
done
[[ -S $sock ]] || fail "engine did not open its socket in 1500 s"

"${pin[@]}" "$home/engine/q4_http" --ipc-sock "$sock" --tokenizer "$model" --max-ctx "$max_ctx" \
  --served-model-name "$served" --default-rsm standard --max-batch "$max_batch" \
  --host "$host" --port "$port" &
http=$!
probe=$host; [[ $host == 0.0.0.0 || $host == "::" ]] && probe=127.0.0.1
for ((n = 0; n < 300; n++)); do
  kill -0 "$engine" 2>/dev/null || fail "engine exited"
  kill -0 "$http" 2>/dev/null || fail "HTTP front end exited"
  if curl --noproxy '*' -fsS --max-time 3 "http://$probe:$port/health" >/dev/null 2>&1; then
    python3 -I "$home/release_cache.py" "$model" "$cal" || true
    echo "aldrise-serve: ready at http://$probe:$port/v1"
    break
  fi
  sleep 1
done
wait -n "$engine" "$http" || true
fail "engine or HTTP front end exited"
