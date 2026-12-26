# MinerU 4.5 远程视觉模型

MinerU2.5-Pro-2605-1.2B 是 MinerU 4.5 的 Standard 和 Advanced 档使用的视觉模型。
此模板部署这个模型，提供 OpenAI 兼容的 chat completions 服务。PDF 解析由另外运行的
MinerU 客户端完成，输入文件及 Markdown、JSON、图片结果保留在客户端机器上。

部署就绪后复制**对外服务名**，并创建**推理服务令牌**。在客户端安装 MinerU，
填写 GPUWorks 根地址：

```bash
pip install 'mineru==4.5.3'
export MINERU_MODEL_VLM_SERVER_URL='https://<gpuworks-host>'
export MINERU_MODEL_VLM_MODEL='<served-model-name>'
export MINERU_MODEL_VLM_API_KEY='<gw-inference-token>'
mineru-kit parse ./example.pdf -o ./output.md --tier standard
```

- MinerU 4.5 在客户端运行版面、文字检测和公式小模型，首次解析时下载（ONNX 约 433 MB）；
  客户端不需要 GPU，也不需要下载本模型。
- 不要同时设置旧变量 `MINERU_VL_API_KEY`、`MINERU_VL_MODEL_NAME`，值不一致时客户端会报错。
- 单个请求的上下文上限为 8192 token，由模型配置决定。
- 模板离线挂载 MinerU 的 logits processor，用来抑制长表格中的重复输出。
- 普通聊天测试不能替代 PDF 解析验证。

模型来源：[OpenDataLab MinerU2.5-Pro-2605-1.2B](https://huggingface.co/opendatalab/MinerU2.5-Pro-2605-1.2B)。
仍在使用 MinerU 2.7 客户端时，选择 MinerU2.5-2509-1.2B 模板。

## 实测性能

### NVIDIA Turing 及以上（`fp16-vllm-nvidia`） · GeForce RTX 2080 Ti × 1（22.0 GiB） · 图像识别

测量日期 2026-12-26（UTC+8）。镜像 `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2`，运行时镜像 ID `sha256:53221cb955a20273180e0edb0fd3d120b8d258edb80e2ce2330b03a5f280e257`，关键参数 `--dtype half`、`--max-model-len 8192`。请求在同一台机器上直接发给引擎，不经过 GPUWorks 网关。正式测量前先预热一次。

| 客户端并发 | 有效请求 | 输入 token/请求 | 输出 token/请求 | TTFT P50 | TPOT P50 | 端到端输出吞吐 | TTFT 最大值 | 端到端延迟均值 | 端到端延迟最大值 | 整组墙钟时间 |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 5/5 | 123 | 24 | 58.95 毫秒 | 2.501 毫秒 | 189.57 token/s | 68.35 毫秒 | 0.126 秒 | 0.149 秒 | 0.633 秒 |
| 4 | 8/8 | 123 | 24 | 134.92 毫秒 | 2.786 毫秒 | 472.01 token/s | 135.85 毫秒 | 0.202 秒 | 0.203 秒 | 0.407 秒 |

每个请求带一张不同的 384 × 192 合成单据图，每条输出均核对了图中的编号，结束原因全部为 stop。token 数来自服务端 `usage`，输出预算 128 token。TTFT 从发起请求算到第一个含正文的流式片段；TPOT =（最后一个含输出的流式事件时间 − 第一个）÷（completion_tokens − 1），P50 基于表中的少量样本。
