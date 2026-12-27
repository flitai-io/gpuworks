# Ming-3.0-asr-tiny

## T-Head PPU-ZW810E × 1 (vLLM 0.34)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Sample | Latency (warm) | Speed |
| --- | ---: | ---: |
| Chinese speech (6 s MP3) | 0.11 s | 53.6x real time |
| English speech (8 s MP3) | 0.15 s | 54.4x real time |

- Pass `language` (such as `zh` or `en`) in `/v1/audio/transcriptions` when you want strict same-language transcription without cross-language translation.
- First startup compiles PPU kernels and warms up DeepGEMM (~2–3 minutes).
