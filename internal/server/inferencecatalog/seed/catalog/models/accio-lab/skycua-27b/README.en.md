# SkyCUA-27B

**SkyCUA-27B** (`Accio-Lab/SkyCUA-27B`, Apache-2.0) is an open-source real-time **Computer-Use Agent (CUA)** model developed by Alibaba's Accio team and Shanghai Jiao Tong University. It pairs a frozen `Qwen3.8-27B` vision-language backbone (`51.77 GiB`) with a dual-speed policy head (`1.31 GiB`) so routine GUI actions execute in a single forward pass while difficult steps can escalate to explicit chain-of-thought reasoning on the same resident weights.

## Profiles

| Profile | Mode | Hardware Requirement | Launch Mode | Measured VRAM (H20-3e) |
| :--- | :--- | :--- | :--- | :---: |
| `bf16-skycua-nvidia` | Unified dual-speed (`vllm_unified`) | 1 × NVIDIA GPU, CC ≥ 8.0, ≥ 80 GiB VRAM (A100-80G / H100 / H20 / H200 / RTX PRO 6000) | `--fast 0` | 57.7 GiB peak |
| `bf16-skycua-split-nvidia` | Split fast/slow (`vllm_split`) | 2 × NVIDIA GPUs on one node, CC ≥ 8.0, ≥ 80 GiB VRAM each | `--fast 0 --slow 1` | GPU 0: 56.9 GiB / GPU 1: 90% KV pool |

## Calling via GPUWorks Gateway

SkyCUA exposes a structured CUA HTTP protocol (`/v1/cua/act`, `/v1/cua/info`, `/readyz`, `/healthz`) rather than OpenAI `/v1/chat/completions`. GPUWorks exposes these routes under the deployment's own gateway address:

```text
${GPUWORKS_URL}/serve/<served_name>/readyz
${GPUWORKS_URL}/serve/<served_name>/v1/cua/info
${GPUWORKS_URL}/serve/<served_name>/v1/cua/act
```

### Health & Info Check

```bash
curl -fsS -H "Authorization: Bearer ${GPUWORKS_API_KEY}" \
  "${GPUWORKS_URL}/serve/skycua-27b/v1/cua/info"
```

### Python Client Example (`skycua.serving.HttpPolicy`)

```python
import io, uuid, httpx
from PIL import Image
from skycua.serving import ActRequest, HttpPolicy, ObservationFrame

img = Image.open("screen.png").convert("RGB")
buf = io.BytesIO()
img.save(buf, format="PNG")
frame = ObservationFrame(img.width, img.height, "png", buf.getvalue())

endpoint = f"{GPUWORKS_URL}/serve/skycua-27b"
with HttpPolicy(endpoint, transport="multipart") as client:
    client._client.headers["Authorization"] = f"Bearer {GPUWORKS_API_KEY}"
    req = ActRequest(
        task="Click the blue Save button",
        domain="desktop",           # grounding | desktop | browser | mobile
        observation=frame,
        mode="skycua_dual",         # skycua_fast | skycua_dual | native_think | native_no_think
        episode_id=uuid.uuid4().hex,
        request_id=uuid.uuid4().hex,
    )
    res = client.act(req)
    print(res.route.accepted, [a.to_dict() for a in res.plan.actions])
```

The server returns normalized `[0, 1]` coordinates and structured GUI actions (`click`, `double_click`, `right_click`, `drag`, `scroll`, `type`, `key`, `hotkey`, `open_app`, `done`, etc.). The client executes the action on the target desktop/browser/emulator and sends the next screenshot.

## Measured Performance

Verified on **NVIDIA H20-3e (141 GiB, CUDA 13.0, Driver 580.126.09)** using `gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1`:

| Mode | Task | Accuracy | Model Latency | Server Latency | Peak VRAM |
| :--- | :--- | :---: | :---: | :---: | :---: |
| `skycua_fast` | 1280×720 Desktop UI (`Save` / `Cancel`) | 100% | 886 ms (warm) | 1,097 ms (warm) | 57.7 GiB |
| `skycua_fast` | 1024×1024 Click Grid 8×8 (10 steps) | 10 / 10 | — | 1,695 ms P50 | 57.7 GiB |
| `skycua_dual` | Easy step → stays on `fast` | 100% | 1,576 ms | 2,187 ms | 57.7 GiB |
| `skycua_dual` (`stall`) | Escalates to `native_think` | 100% | 8,262 ms | 8,839 ms | 57.7 GiB |
| `native_think` | Explicit CoT reasoning on shared backbone | 100% | 7,561 ms | 7,896 ms | 57.7 GiB |
| `vllm_split` (2 × H20-3e) | Concurrent 2 × `native_think` + 3 × `skycua_fast` | 5 / 5 | — | Fast: 1,030 ms (`0.3 ms` queue)<br>Slow: 3,109–3,563 ms (`0.1 ms` queue)<br>Total wall: 3,573 ms | GPU 0: 56.9 GiB<br>GPU 1: 123.8 GiB |

On H20-3e, the fast action path runs **8.5× faster** than explicit chain-of-thought (`886 ms` vs `7,561 ms`). In 2-GPU `vllm_split` mode, fast requests run without head-of-line blocking behind concurrent slow CoT generations, and dedicated async vLLM slow workers cut slow-path latency by **2.2×** (`3.1–3.6 s` vs `7.9 s`). Higher-TFLOPS Hopper/Blackwell GPUs (H100 / H200 / RTX PRO 6000) achieve proportionally lower fast-path prefill latency.

## Known Limitations

- **Dedicated CUA Wire Protocol**: SkyCUA serves `/v1/cua/act` and does not implement OpenAI `/v1/chat/completions`, so it is not directly usable from generic chat UIs or the GPUWorks Chat Playground.
- **Dense BF16 Single-Rank Policy**: Upstream `Qwen35Backend` requires dense BF16 weights on `TP=1` (no quantization or tensor parallelism), requiring at least an 80 GiB NVIDIA GPU per worker.
- **First Cold-Start Compilation**: On first launch in a fresh container, FlashInfer and Triton JIT-compile SM-specific CUDA kernels (`gdn_delta_rule` and `sampling`), which can take several minutes before `/readyz` turns ready.
