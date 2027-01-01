# MiniCPM-o 5.5 PPU-ZW810E Full-Duplex Realtime Bridge Recipe

- **Output**: `internal/server/inferencecatalog/seed/catalog/models/openbmb/minicpm-o-5_5/assets/minicpmo55-ppu-realtime-bridge.tar.gz`
- **Target specs**: `openbmb/minicpm-o-5_5` (`bf16-flagos-ppu-810e-realtime-1x`).
- **Rebuild & verify**:
  ```bash
  python3 build/inference-templates/minicpm-o-5_5-ppu-duplex/build.py
  python3 build/inference-templates/minicpm-o-5_5-ppu-duplex/build.py --check
  python3 -m unittest discover -s build/inference-templates/minicpm-o-5_5-ppu-duplex -p 'test_*.py'
  ```
- **Verification**: Validated on 1x T-Head PPU-ZW810E (96 GiB) with `harbor.baai.ac.cn/flagrelease-public/sglang-plugin-fl:minicpm-o-5.5-zhenwu-20261230` on 2026-12-30/31: 70.2 GiB peak VRAM, 68.0–76.3 ms warm unit latency on `fl-duplex/1`, and full end-to-end OpenAI `/v1/realtime` spoken reply + transcript + barge-in verified over the bridge.

## What this asset does

Wraps the image's internal `sglang serve --model-type fl-duplex` WebSocket service (`/v1/duplex`, `fl-duplex/1` binary PCM protocol) with a lightweight FastAPI/Uvicorn adapter exposing standard OpenAI Realtime (`/v1/realtime`), `/health`, and `/v1/models` so GPUWorks Realtime Playground and standard OpenAI Realtime clients work out of the box on a single 96 GiB PPU-ZW810E card.
