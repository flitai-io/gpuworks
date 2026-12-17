# DeepSeek-V4.1-Flash-1214

DeepSeek 2026-12-12 发布的 V4.1-Flash 升级版，权重结构与 [DeepSeek-V4.1-Flash-1017](../deepseek-v4.1-flash-1017/README.zh-CN.md) 完全相同（`config.json` 一致）：748B 参数（552B 主干 + 196B Engram），1M 上下文，文本与图片输入，MIT 许可。相比 1017，1214 主要改进智能体编码与长程任务，支持并行工具调用，减少工具往返。官方推荐采样参数 `temperature=1.0`、`top_p=1.0`。

## 配方

| 配方 | 硬件 | 说明 |
| --- | --- | --- |
| `fp8-pico-nvidia-gb10-tp4` | DGX Spark（GB10）× 4，每节点 1 卡，**RoCE 交换机** | Pico v2 spark-max Wave 12 引擎（126 个会话槽、640 行宽步，本档输出逐位精确）+ Mia's AI Lab 1214 配方的前端（1214 编码、图像输入、Anthropic `/v1/messages`），1M 上下文；权重按 rank 预转换，见下文 |
| `fp8-pico-nvidia-gb10-tp4-max-speed` | 同上 | 同一引擎与权重，Wave 12 的 max-speed 档：FP4/FP8 解码与预填充路径、OEA 与重新校准的门控；高并发吞吐约为默认档的 1.4–1.6 倍，输出不再逐位精确 |
| `fp8-pico-nvidia-gb10-tp4-turbo` | 同上 | max-speed 再加放宽的草稿接受与验证行的 MoE 专家裁剪：单路约 1.6 倍，**有损**（单路 GSM8K 94.5%，默认档 99.0%） |
| `fp8-pico-nvidia-gb10-tp4-ring` | DGX Spark（GB10）× 4，**环形组网（无交换机）** | 默认档的引擎与权重，走环形组网（`--topology ring`）；**尚未在真机上验证** |
| `exl3-tensorfold-nvidia-gb10-tp2` | DGX Spark（GB10）× 2，每节点 1 卡，RoCE | Mia's AI Lab 1214 双机配方（TensorFold `83b5b7f1` + 74 个补丁），Mia-AiLab EXL3 2.9bpw 权重，Engram 按 rank 打包，TP2，1M 上下文，8 个并发槽，图像输入，Anthropic `/v1/messages`；见下文 |

## DGX Spark（GB10）× 4

四台 DGX Spark 以 TP4 运行，每台一个 rank，rank 之间走 RoCE；rank 0 对外提供 OpenAI 兼容接口与 Anthropic `/v1/messages`，并运行图像编码器。

- **引擎与前端**：镜像 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/pico-dgx-ds4:mia1214-2f87081-r3` 内含两套引擎：Mia's AI Lab `DeepSeek-V4.1-Flash-1214-4x-DGX-Sparks` v1.2（`2f87081`，16 个会话槽）与 Pico v2 spark-max Wave 12（bonellisystems `fa535b1`，126 个会话槽），前端都用 Mia 配方的 dsfront（1214 编码）。模板各档通过启动器的 `--profile` 选择：默认 `w12-lossless`，另有 `w12-max-speed`、`w12-turbo`，以及 Mia 原配方 `lossless`、`oea`。
- **权重**：从官方 1214 检查点按 rank 转换，发布在 ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-pico-dgx-ds4-tp4`，每个 rank 一个子目录（`rank<r>/`：约 72.4 GiB 的权重文件与两个 Engram 分片，约 128.4 GB）；`rank0/` 另含 tokenizer 与 `vision/`（视觉塔 266 个张量与检查点自带的 `inference/vision.py`、`image_processor.py`、`config.json`，约 0.97 GB）。每个节点只下载自己那一份。
- **图像**：rank 0 在容器内运行检查点自带视觉塔的编码器（PyTorch），单个请求最多 50 张图；编码器本身也能处理视频帧，但模型只声明了文本和图像输入，平台网关不接受视频；编码器异常退出时按 2 s、10 s、60 s、300 s、15 min 退避重启，期间图片请求返回 503，文本不受影响。首个图片请求约 8 秒（编码器预热），之后约 0.5 秒。
- **自定义参数**：部署表单「自定义参数」里的参数由启动器分发：dsfront 的选项（如 `--thinking`、`--no-thinking`、`--effort N`、`--temperature`、`--top-p`、`--max-tokens`、`--encoding`、`--table-tokens`）给前端，并替换默认值；`--no-prediction` 去掉默认的 `--prediction`；其余参数（如 `--setenv DSGB10_OEA=4,12,9`、`--slots N`）追加给每个 rank 的引擎，后出现的生效；`--profile` 切换档位。由平台管理的选项（`--listen`、`--model-name`、`--tokenizer`、`--fleet`、`--rank` 等）会被拒绝并提示。环境变量里的 `DSGB10_*` 会覆盖模板中同名的 `--setenv`。
- **节点前提**：四台在同一个「主机 RDMA」参数网络上（每台两条 RoCE rail）；docker 使用 cgroupfs 驱动；模型目录若在 loop 设备上，需开启 direct I/O（`losetup --direct-io=on`，重启失效）；首次部署前清一次页缓存（GB10 是统一内存，页缓存会挤占会话存储）。

### 实测（2026-12-15，4 × DGX Spark，200G RoCE 交换机）

直连 rank 0，代码类提示，`temperature=0`，每个请求输出 4096 token；合计吞吐（tok/s）：

| 档位 | 1 路 | 4 路 | 8 路 | 16 路 | 32 路 | 64 路 |
|---|---:|---:|---:|---:|---:|---:|
| Mia 1214 原配方（`--profile lossless`，16 槽） | 135 | 211 | 246 | 297 | — | — |
| `w12-lossless`（默认） | 133 | 196 | 235 | 324–348 | 444 | 607 |
| `w12-max-speed` | 138 | 240 | 312 | 476–503 | 703 | 981 |
| `w12-turbo` | 216 | — | — | 549 | — | — |

精度（GSM8K 前 200 题 / HumanEval 164 题，贪心）：`w12-lossless` 99.0% / 97.6%（逐位精确，与并发无关）；`w12-max-speed` 并发 1 为 99.0% / 95.1%，并发 16 为 98.5–99.0% / 96.3%；`w12-turbo` 并发 1 为 94.5% / 96.3%。

- turbo 的提速来自投机验证行只算少数专家：多路批量时影响小，**单路**精度损失明显（上表为并发 1 的结果），请按场景选择。
- 首 token：短提示 0.13–0.15 s；16 路 4K 输出时 p50 0.3 s。

**Prefill**（2026-12-16，经网关，随机内容的提示、不命中前缀缓存，`max_tokens=1`，首 token 时间即 prefill 时间；部署预热后测量）：

| 输入 | `w12-lossless` 首 token | 速度 | `w12-max-speed` 首 token | 速度 |
|---:|---:|---:|---:|---:|
| 2K | 0.36 s | 5,400 tok/s | 0.35 s | 5,900 tok/s |
| 8K | 0.85 s | 9,500 tok/s | 0.66 s | 11,900 tok/s |
| 32K | 2.8 s | 11,300 tok/s | 2.1 s | 15,400 tok/s |
| 128K | 10.7 s | 11,800 tok/s | 7.8 s | 16,300 tok/s |
| 256K | 21.3 s | 11,900 tok/s | 15.4 s | 16,500 tok/s |
| 8 个 8K 同时 | 1.0–6.9 s | 合计 9,200 tok/s | 0.8–5.3 s | 合计 11,900 tok/s |

部署刚启动后的头几个长请求明显更慢（128K 约 22 s），之后稳定在上表水平。

## DGX Spark（GB10）× 4 · Hyperflare

档位 `fp4-flare-nvidia-gb10-tp4`：用 NVIDIA Hyperflare（`flare` 0.7.5）运行 Local Inference Lab 为 4 台 DGX Spark 发布的 1214 签名运行包（Hugging Face `local-inference-lab/DeepSeek-V4.1-Flash-1214-FLARE` 的 `gb10` 分支）。专家权重为 MXFP4，使用 DSpark 投机解码（每次最多 7 个草稿 token，自适应验证），32 个请求槽，1M 上下文，支持文本和图像输入。

- **镜像**：`gpuworks-runner:cuda13.2-flare0.7.5-r1`，内容是官方 release 二进制，加上 NVIDIA 的 CUDA 13.2 forward-compat 用户态驱动（`cuda-compat-13-2` 595.58.03）和 RDMA 用户态库。
  - DGX OS 自带的 580 驱动（CUDA 13.0）不认识运行包里 CUDA graph 的一个 kernel-node 属性，`flare run` 会在 “Prepare execution” 报 `CUDA_ERROR_INVALID_VALUE`。
  - 镜像入口检测到宿主驱动低于 595 时，自动改用 compat 库；驱动为 595 或更新时使用宿主驱动。宿主机不需要升级驱动。
- **权重**：上游运行包原样按 rank 分组，发布在 ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-FLARE-gb10-tp4`。每个 `rank<r>/` 含签名运行包（`model.safetensors`）、`publisher.json`，以及该 rank 的权重、内核、graph 和 Engram 分片，约 129.6 GB。每个节点只下载自己那一份。
- **启动**：每个节点以 `flare run --rank <r> --rendezvous <rank0>:<port> --prestaged` 读取本节点的文件。Flare 每次启动都会校验运行包签名；模板用 `--dangerously-approve-key` 和 `--dangerously-accept-publisher` 只接受这个发布者（Local Inference Lab，公钥指纹 `937c0143…`），这同时表示接受模型的 MIT 许可。从容器创建到可以服务约 40 秒。
- **节点前提**：四台在同一个「主机 RDMA」参数网络上（每台两条 RoCE rail）；Engram 表从磁盘用 io_uring 读取，所以模板带 `seccomp=unconfined`。

### 实测（2026-12-17，4 × DGX Spark，200G RoCE 交换机）

经平台网关，代码类提示，`temperature=0`，每个请求输出 4096 token，默认开启思考；合计吞吐（tok/s）：

| 并发 | 合计 tok/s | 每路 p50 | 首 token p50 / max |
|---:|---:|---:|---|
| 1 | 107 | 107 | 0.23 s |
| 4 | 189 | 56 | 0.89 / 1.69 s |
| 16 | 323 | 22 | 2.97 / 5.21 s |
| 32 | 480 | 17 | 1.96 / 3.87 s |

精度（GSM8K 前 200 题 / HumanEval 164 题，贪心，16 并发）：95.0% / 96.3%。

**Prefill**（经网关，随机内容的提示、不命中前缀缓存，`max_tokens=1`）：

| 输入 | 首 token | 速度 |
|---:|---:|---:|
| 2K | 0.58 s | 3,600 tok/s |
| 8K | 1.17 s | 6,800 tok/s |
| 32K | 3.40 s | 9,300 tok/s |
| 128K | 12.3 s | 10,300 tok/s |
| 256K | 24.5 s | 10,400 tok/s |

与 `fp8-pico-nvidia-gb10-tp4`（默认档）相比：单路约 0.8 倍，4 路和 16 路持平，32 路略高；prefill 稍低；最多 32 个请求槽（pico 为 126）。图像理解可用，一张约 400 token 的图片端到端约 1.4 s 出首 token。

## DGX Spark（GB10）× 2

两台 DGX Spark 以 TP2 运行，每台一个 rank。

- **引擎**：镜像 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/tensorfold-dsv41:mia1214-f0e2a37-r1` 是 Mia's AI Lab `DeepSeek-V4.1-Flash-1214-2x-DGX-Sparks`（`f0e2a37`）构建的 TensorFold 引擎（`83b5b7f1` + 74 个补丁，NVIDIA PyTorch 26.07），内置该配方为这份权重在 1M 上下文、4 或 8 个槽位下生成的运行资产（RoPE 表、token map、sm_121 Triton AOT 内核）和视觉编码器。启动器 `/opt/dsv41/serve.py` 按平台的 peers 文件设置配方的引擎环境变量，rank 0 运行 `tensorfold-dsv41 serve` 与图像编码器，rank 1 运行 `tf-dsv41 follow`。
- **权重**：主权重是 `Mia-AiLab/DeepSeek-V4.1-Flash-1214-EXL3-v3-2.9bpw`（212.95 GB，两台各一份，ModelScope 与 Hugging Face 都有）；Engram 表从官方 47/48 号分片按两个 rank 打包，发布在 ModelScope `gpuworks/DeepSeek-V4.1-Flash-1214-engram-tensorfold-tp2`，每个节点只下载自己那份（约 101 GB）。
- **首次启动**约 10 分钟（引擎写入 prepared 状态，存在托管目录 `/state`，之后复用）；之后约 6 分钟。
- **默认开启思考**（`--reasoning-effort high`）；单个请求可用 `chat_template_kwargs.enable_thinking=false` 关闭。自定义参数原样追加给 rank 0 的 `tensorfold-dsv41 serve`；环境变量里的 `TF_*`、`NCCL_*` 覆盖配方的同名设置。

### 实测（2026-12-15，2 × DGX Spark，200G RoCE）

关闭思考，代码类提示，每个请求输出 4096 token：

| 并发 | 合计 tok/s | 每路 p50 | 首 token p50 / max |
|---:|---:|---:|---|
| 1 | 85–89 | 85–89 | 0.23–0.27 s |
| 2 | 119 | 63 | 0.35 / 0.47 s |
| 4 | 142–144 | 36–38 | 0.6 / 0.9 s |
| 8 | 160 | 21 | 1.1 / 1.9 s |

GSM8K 前 200 题 98.5%，HumanEval 164 题 97.0%（4 并发，贪心）。8 个槽与 4 个槽占用的内存相同（KV 池 200 万 token 共享），加载后每台剩约 4–6 GiB。图像理解可用，文字识别偶有个别字母错误（2.9bpw 量化）。

**Prefill**（同上测法）：2K / 8K / 32K / 128K / 256K 输入的首 token 为 0.93 / 3.1 / 11.5 / 49.6 / 110 s，即 2,100–2,800 tok/s；多个请求的 prefill 依次进行，8 个 8K 同时到达时合计约 2,600 tok/s，首 token 3.3–24.9 s。

与 4 卡默认档相比：单路约 0.65 倍、4 路约 0.7 倍，并发上限 8（4 卡 126）；两台机器即可运行。
