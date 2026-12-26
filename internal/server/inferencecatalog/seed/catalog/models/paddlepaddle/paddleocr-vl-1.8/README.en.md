# PaddleOCR-VL-1.8

## Apple silicon (mlx-vlm 0.8.6)

Checked on 2026-12-27 through a GPUWorks deployment and its gateway on a Mac Studio (M4 Max, 16-core CPU / 40-core GPU, 128 GB, macOS 26.5), with the environment package `metal15.0-mlx-vlm0.8.6-r1` and the profile `bf16-mlx-vlm-apple`: every character of an invoice image with Chinese and English text, an amount and a table was read correctly (prompt `OCR:`), at 424 tok/s decode in the engine log.

- Call `/v1/chat/completions` with the image as `image_url` and the prompt `OCR:`.
- Needs macOS 15 or later.
