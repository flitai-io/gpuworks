# Ming-3.0-tts-tiny

## NVIDIA H20-3e × 1 (vllm-omni 0.34)

Measured on 2026-12-27 on one H20-3e (140 GB) with the image `cuda13.0-vllm-omni0.34.0-r1` and the launch arguments of the profile `bf16-vllm-nvidia-general`.

| Concurrency | P50 per request | Requests/s | Combined speed (audio length / wall time) |
| ---: | ---: | ---: | ---: |
| 1 | 0.79 s | 1.31 | 8.1x |
| 4 | 0.86 s | 4.62 | 26.4x |
| 16 | 1.28 s | 11.76 | 68.7x |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Describe a voice in `instructions`, for example "a young woman with a gentle voice".
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text`; both are required.
- It takes about 36 GiB of GPU memory in all and needs a GPU with 48 GB or more. It compiles and warms up at start, which takes about six and a half minutes.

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
