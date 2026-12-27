# Fish Audio Drama 3

## Licence

The weights are under the Fish Audio Community License. Research and non-commercial use is free. Commercial use is allowed only while the total revenue of the company and its affiliates over the last 12 months is below USD 500,000; above that it needs a separate written license from Fish Audio. Offering the model to third parties as a speech generation service (a Hosted Service) needs a separate license whatever the revenue. Read the [full license](https://huggingface.co/fishaudio/drama-3/blob/main/LICENSE) before use.

## NVIDIA H20-3e × 1 (vllm-omni 0.32)

Measured on 2026-12-27 on one H20-3e (140 GB) with the image `cuda13.0-vllm-omni0.32.0-r2` and the launch arguments of the profile `bf16-vllm-nvidia-general`.

| Concurrency | P50 per request | Requests/s | Combined speed (audio length / wall time) |
| ---: | ---: | ---: | ---: |
| 1 | 0.97 s | 0.93 | 7.4x |
| 4 | 1.25 s | 2.94 | 22.7x |
| 16 | 1.74 s | 7.94 | 61.9x |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Write delivery cues in the text, for example `[laughs] What a lovely day`.
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text`; both are required.
- The BF16 weights take 37.5 GiB, so the profile needs a GPU with 80 GB or more; the engine reserves about nine tenths of the card at start.
- Runs on vllm-omni 0.32; 0.34 does not support this model. With the weights on a local disk it starts in about five and a half minutes.

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `mlx4-mlx-audio-apple`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters) | 3.72 s for 10.1 s of audio |
| Generation time / audio length, one request | 0.37 |
| 4 concurrent requests, P50 per request | 12.6 s |
| 4 concurrent requests, combined | 2.3x real time |
| Process memory | 23 GB, about 30 GB after long texts |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Write delivery cues in the text, for example `[laughs] What a lovely day`; the model takes no separate style description.
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text`; both are required.
- The engine handles one request at a time; concurrent requests queue.
- Audio is returned as WAV; the environment package has no MP3 encoder.
- Needs macOS 15 or later.
