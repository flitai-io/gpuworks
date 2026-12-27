# Cohere Transcribe 2.0

## Apple silicon (mlx-audio 0.6.13)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-audio0.6.13-r2` and the profile `mlx8-mlx-audio-apple`. 4.8 seconds of Chinese and 3.4 seconds of English synthetic speech were transcribed word for word, in 0.31 seconds for the first request and about 0.1 seconds after it.

- Call `/v1/audio/transcriptions` and name the language in the form field `language` (`zh`, `en`).
- Needs macOS 15 or later.
