# Ming-3.0-tts-tiny

## T-Head PPU-ZW810E × 1 (vllm-omni 0.34)

Measured on 2026-12-27 on one PPU-ZW810E (96 GiB) with the image `hggc13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `bf16-vllm-ppu`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters, warm) | 1.40 s for 6.00 s of 44.1 kHz WAV (4.29x real time) |
| One English sentence (warm) | 0.94 s for 4.08 s of 44.1 kHz WAV (4.35x real time) |
| 4 concurrent requests, P50 / combined | 1.48 s / 15.54x real time |
| Peak GPU memory | 28.3 GiB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Describe a voice in `instructions`, for example "a young woman with a gentle voice".
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text`; both are required.
- First startup compiles PPU kernels and warms up DeepGEMM and CUDA graphs, taking several minutes.

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `mlx8-mlx-audio-apple`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters) | 2.59 s for 6.4 s of audio |
| Generation time / audio length, one request | 0.40 |
| 4 concurrent requests, P50 per request | 10.3 s |
| 4 concurrent requests, combined | 2.0x real time |
| Process memory | about 10 GB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Pick a built-in voice in `voice` (灵小柔, 灵楷, US_James) or describe one in `instruct`.
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text`; both are required.
- Sentences repeated back to back may be skipped, and a cloned voice occasionally misreads a word.
- The engine handles one request at a time; concurrent requests queue.
- Audio is returned as WAV; the environment package has no MP3 encoder.
- Needs macOS 15 or later.
