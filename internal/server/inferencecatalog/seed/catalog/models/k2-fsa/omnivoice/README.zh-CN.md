# OmniVoice

## 许可

上游代码采用 Apache-2.0 许可，但预训练模型权重采用 CC-BY-NC 许可（仅限非商业用途）。使用前请阅读[模型说明](https://huggingface.co/k2-fsa/OmniVoice)。

## 平头哥 PPU-ZW810E × 1（vllm-omni 0.34）

2026-12-27 用镜像 `hggc13.0-vllm-omni0.34.0-r1` 和档位 `fp32-vllm-ppu` 的启动参数在一张 PPU-ZW810E（96 GiB）上实测。

| 项目 | 结果 |
| --- | --- |
| 一句中文（30 字，热延迟） | 0.53 秒生成 6.00 秒 24 kHz WAV（11.4 倍实时） |
| 一句英文（热延迟） | 0.37 秒生成 3.68 秒 24 kHz WAV（9.9 倍实时） |

生成的中英文语音由 ASR 模型转写回来核对，与原文一致。

- 支持零样本声音克隆（`ref_audio` + 可选 `ref_text`）、音色属性设计（`instructions`，英文用逗号加空格分隔如 `female, warm`，中文用全角逗号分隔如 `女，温柔`）以及 600+ 语种（`language`）。
- 输出音频采样率为 24 kHz。
