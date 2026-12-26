# PaddleOCR-VL-1.8

## Apple 芯片（mlx-vlm 0.8.6）

2026-12-27 在 Mac Studio（M4 Max 16 核 CPU / 40 核 GPU，128 GB，macOS 26.5）上经 GPUWorks 部署与网关验证，环境包 `metal15.0-mlx-vlm0.8.6-r1`，档位 `bf16-mlx-vlm-apple`：一张含中英文、金额与表格的发票图片（提示词 `OCR:`）文字全部识别正确，引擎记录的 decode 为 424 tok/s。

- 请求用 `/v1/chat/completions`，图片以 `image_url` 传入，提示词写 `OCR:`。
- 要求 macOS 15 及以上。
