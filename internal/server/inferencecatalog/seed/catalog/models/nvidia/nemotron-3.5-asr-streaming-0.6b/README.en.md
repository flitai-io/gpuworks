# Nemotron 3.5 ASR Streaming 0.6B

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `mlx8-mlx-audio-apple`. 4.8 seconds of Chinese and 3.4 seconds of English synthetic speech were transcribed word for word, in 0.47 seconds for the first request and about 0.06 seconds after it, with 1–1.2 GB of process memory.

- Call `/v1/audio/transcriptions`. The form field `language` takes a locale (`zh-CN`, `en-US`) and is detected when omitted; a bare `zh` is an error.
- The endpoint answers once the whole clip is uploaded; it does not transcribe a live stream.
- Needs macOS 15 or later.
