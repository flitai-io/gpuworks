# NVIDIA Nemotron 3.5 Transcribe

An offline speech transcription and translation model for 40 languages. English, German, French, Spanish and others are in its top quality level; Mandarin is "supported, may need fine-tuning". The weights are under the [OpenMDW 1.1](https://openmdw.ai/license/1-1/) license.

## NVIDIA H20-3e × 1 (vLLM 0.35)

Measured on 2026-12-27 on one H20-3e (140 GB) with the image `cuda13.2-vllm0.35.0-r1` and the launch arguments of the profile `fp8-vllm-nvidia-general`, on 4 to 18 second clips of Chinese and English synthetic speech.

| Concurrency | P50 per request | Combined speed (audio length / wall time) |
| ---: | ---: | ---: |
| 1 | 0.11 s | 47x |
| 8 | 0.27 s | 154x |
| 32 | 0.72 s | 236x |

All 2,208 characters of 40 clips were transcribed correctly, and a 5-minute recording that mixes Chinese and English took 2.2 seconds.

- Call `/v1/audio/transcriptions`; `language` takes `zh`, `en` and so on, and is detected when omitted.
- For translation, transcripts with speaker labels and questions about a recording, use `/v1/chat/completions`: attach the audio to the message and state the request. Set `chat_template_kwargs: {"enable_thinking": false}` for transcription and translation: the model thinks by default, and a transcription request may then be answered with something else. Keep thinking on for questions about a recording.
- One file can be up to 1 hour long and 180 MB; the endpoint answers once the whole file is uploaded and does not transcribe a live stream.
- Needs a Hopper or newer GPU with 48 GB or more; the weights and runtime take about 36 GiB and the rest is KV cache. With the weights on a local disk it starts in about three and a half minutes.
