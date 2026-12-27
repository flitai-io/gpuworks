# ZONOS3-Mini

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `bf16-mlx-audio-apple`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters) | 0.52 s for 6.1 s of audio |
| Generation time / audio length, one request | 0.09 |
| 4 concurrent requests, P50 per request | 1.8 s |
| 4 concurrent requests, combined | 11.4x real time |
| Process memory | 0.9–1.9 GB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- `voice` is required and must match the language of the text: `meilin` and `haoran` speak Chinese, and an English voice garbles it.
- Voice cloning: send the reference clip as a data URL in `ref_audio`; no transcript is needed.
- The engine handles one request at a time; concurrent requests queue.
- Audio is returned as WAV; the environment package has no MP3 encoder.
- Needs macOS 15 or later.
