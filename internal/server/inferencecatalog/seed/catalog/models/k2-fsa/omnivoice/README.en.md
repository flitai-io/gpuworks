# OmniVoice

## Licence

The upstream code is Apache-2.0, while the pre-trained model weights are licensed under CC-BY-NC (non-commercial use only). Read the [model card](https://huggingface.co/k2-fsa/OmniVoice) before use.

## T-Head PPU-ZW810E × 1 (vllm-omni 0.34)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `fp32-vllm-ppu`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters, warm) | 0.53 s for 6.00 s of 24 kHz WAV (11.4x real time) |
| One English sentence (warm) | 0.37 s for 3.68 s of 24 kHz WAV (9.9x real time) |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Supports zero-shot voice cloning (`ref_audio` + optional `ref_text`), voice attribute design (`instructions` using comma-separated English tags such as `female, warm` or Chinese full-width comma tags such as `女，温柔`), and 600+ languages (`language`).
- Output sample rate is 24 kHz.
