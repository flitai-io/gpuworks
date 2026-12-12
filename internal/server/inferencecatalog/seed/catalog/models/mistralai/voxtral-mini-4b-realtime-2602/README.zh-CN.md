# Voxtral-Mini-4B-Realtime-2602

Ampere 及以上 NVIDIA 档使用 `cuda13.0-vllm0.34.0-r1`。启动补丁校验 vLLM 0.34.0 源文件的 SHA-256。

## H20 真机转写验证

部署 4 使用内置模板 207 的 `bf16-vllm-nvidia-general` 档，保留模板参数，在 `h20-verify` 的 GPU 6（单卡 H20-3e，TP=1）运行。实际镜像 ID 为 `sha256:b37a869440764e7fe978c02ca0fc3664ccd310dedb8ff004d9386cd04c696201`，引擎为 vLLM 0.34.0、CUDA 13.0.2。启动命令采用模板参数 `--tokenizer-mode mistral`，加载 ModelScope 权重 `141644289778c0004454ce25764e5e9827f6d5d5`。启动补丁校验并修改 `connection.py` 和 `voxtral_realtime.py` 后，约 1 分钟进入运行中。

使用控制台 WebSocket `/api/v1/playground/v1/realtime` 发送一段 15.95 秒的英文语音。普通流式转写返回 211 个增量事件及 `transcription.done`，音频发送完后 2.04 秒结束。仅发送最终提交（final commit）也收到 `transcription.done`，耗时 1.87 秒。样本中有一句转写有误。带 API key 的对外 `/v1/realtime` 和结尾无静音时的尾词保留情况仍待验证。

## GPUWorks 实测性能

### Ampere 及以上 · BF16（`bf16-vllm-nvidia-general`） · GeForce RTX 3090 × 1（24.0 GiB/卡） · 性能实测镜像 0.30.0-r4

测量记录日期 2026-12-07（UTC+8）。引擎 `vllm`（镜像版本标注 `0.30.0`），镜像 `gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4`，运行时镜像 ID `sha256:cc8079ab991e3bb69602efcbb7c716b4ead4956d7f70c2c089f929aa59f8a73f`。部署并行度为 `TP=1`。

权重来自 ModelScope 的 `mistralai/Voxtral-Mini-4B-Realtime-2602`。记录的权重版本为 `141644289778`。请求经 GPUWorks 网关发送。正式测量前先预热一次。

实时转写（通过 WebSocket 发送 PCM16，16 kHz 单声道）
音频时长（秒） `9.270`。

| 客户端并发 | 有效请求 | 端到端延迟 P50 | 整体吞吐 | 端到端延迟均值 | 端到端延迟最大值 | 整组墙钟时间 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5 | 2.903 秒 | 0.343 请求/秒 | 2.906 秒 | 2.960 秒 | 14.566 秒 |
| 4 | 8 | 5.157 秒 | 0.772 请求/秒 | 5.156 秒 | 5.894 秒 | 10.361 秒 |

正式测量中并发 1 发起 5 个，有效 5 个，并发 4 发起 8 个，有效 8 个。各组失败及排除均为 0，预热请求单独执行。并发 1 先于并发 4 运行；并发 4 复用了并发 1 完成后的运行状态，未单独预热。P50 基于表中的少量样本。
