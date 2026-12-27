# Ming-3.0-tts-0.5B

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `mlx8-mlx-audio-apple`.

| Item | Result |
| --- | --- |
| One Chinese sentence (30 characters) | 0.99 s for 5.2 s of audio |
| Generation time / audio length, one request | 0.19 |
| 4 concurrent requests, P50 per request | 3.5 s |
| 4 concurrent requests, combined | 5.3x real time |
| Process memory | 1.9–2.2 GB |

The generated Chinese and English speech was transcribed back with an ASR model and matched the text.

- Pick a built-in voice in `voice` (灵小柔, 灵楷, US_James) or describe one in `instruct`.
- Voice cloning: send the reference clip as a data URL in `ref_audio` and its transcript in `ref_text` (optional).
- The engine handles one request at a time; concurrent requests queue.
- Audio is returned as WAV; the environment package has no MP3 encoder.
- Needs macOS 15 or later.
