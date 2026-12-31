# 用 MinerU 连接远程视觉模型

GPUWorks 负责部署 MinerU 视觉模型、管理 GPU 资源并提供推理网关。MinerU
客户端负责读取 PDF、渲染页面、调用模型和生成 Markdown、JSON 与图片。
输入 PDF 和解析结果保存在运行 MinerU 的机器上。

## 部署视觉模型

1. 按客户端版本在**推理模板**中选择模型，再选 NVIDIA 配方：

   | MinerU 客户端 | 推理模板 | 上下文上限 |
   |---|---|---|
   | 4.5（推荐） | `MinerU2.5-Pro-2605-1.2B` | 8192 token |
   | 2.7.6 | `MinerU2.5-2509-1.2B` | 16384 token |

2. 选择节点、GPU 资源和副本数，下载模板固定版本的模型权重，创建部署。
3. 等待部署状态为运行中，在实例日志确认引擎启动完成。
4. 记下部署的**对外服务名**；在 **API 令牌 → 推理服务令牌**创建调用凭据。

根据客户端版本和显卡选择配方。仅 2.7.6 的 Turing 配方需要强制使用 V1 接口。

| MinerU 客户端 | NVIDIA 显卡 | 镜像 | logits processor 接口 |
|---|---|---|---|
| 4.5 | Turing 及以上 | `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` | vLLM 默认接口 |
| 2.7.6 | Ampere 及以上 | `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` | Model Runner V2，支持客户端传入的 `no_repeat_ngram_size` |
| 2.7.6 | Turing | `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` | V1，保留 `VLLM_USE_V2_MODEL_RUNNER=0` |

各配方均使用 FP16，通过模板资产离线挂载 MinerU 的 logits processor，抑制长表格中的重复输出。
启动时无需安装 Python 包。请按镜像要求准备 NVIDIA 驱动，模型文件大小不等于推理所需显存。

使用 MinerU 2.7.6 和 Turing 配方在 Quadro RTX 8000（SM 7.5）上验证过单页 PDF 解析。
请求经 GPUWorks 网关，输出的 Markdown 包含正文和表格。

模型提供 `/v1/chat/completions`，采用 MinerU 专用的版面与内容识别提示词。
普通聊天成功不代表 PDF 解析可用，应使用下面的 MinerU 客户端验证。

## 配置解析客户端

MinerU 4.5 的 Standard 和 Advanced 档调用远程视觉模型，同时在客户端运行版面、
文字检测和公式小模型。小模型在首次解析时下载（ONNX 约 433 MB），可以只用 CPU。
客户端不需要 NVIDIA GPU，也不需要安装 vLLM。

```bash
python3.12 -m venv .venv-mineru
. .venv-mineru/bin/activate
pip install 'mineru==4.5.3'

export MINERU_MODEL_VLM_SERVER_URL='https://<gpuworks-host>'
export MINERU_MODEL_VLM_MODEL='<served-model-name>'
export MINERU_MODEL_VLM_API_KEY='<gw-inference-token>'
```

`MINERU_MODEL_VLM_SERVER_URL` 填控制面的可访问入口，客户端会拼接 `/v1/models` 和
`/v1/chat/completions`。不要填计算节点的引擎端口或控制台的 `/api/v1/playground` 路径。
模型名必须与部署一致，显式设置可避免多模型网关中选错模型。`gwp_` 平台令牌不能替代
推理服务令牌。这三项也可以写进 `~/.mineru/config.yaml` 的 `model.vlm`。

从 2.7 或 3.x 升级时，先取消旧变量 `MINERU_VL_API_KEY` 和 `MINERU_VL_MODEL_NAME`：
它们与新设置不一致时，客户端会拒绝运行。

先核对鉴权和模型名称，再解析一份小 PDF：

```bash
curl --fail-with-body "$MINERU_MODEL_VLM_SERVER_URL/v1/models" \
  -H "Authorization: Bearer $MINERU_MODEL_VLM_API_KEY"

mineru-kit parse ./example.pdf -o ./output.md --tier standard
```

检查生成的 `output.md`。`--tier advanced` 使用同一个部署，投入更多推理计算；
`flash` 和 `basic` 档不调用视觉模型。PDF 页面由客户端转成图片，识别请求经 GPUWorks 网关
路由到模型实例；输入文件和结果文件不进入平台任务管理。

### 继续使用 2.7.6 客户端

已部署 `MinerU2.5-2509-1.2B` 时，保持原来的客户端版本和命令：

```bash
pip install 'mineru==2.7.6' 'mineru-vl-utils==0.2.8'

export MINERU_VL_MODEL_NAME='<served-model-name>'
export MINERU_VL_API_KEY='<gw-inference-token>'
mineru -p ./example.pdf -o ./output \
  -b vlm-http-client -u 'https://<gpuworks-host>'
```

不要退回 2.7.0：该版客户端在没有安装本地推理依赖时报 `No module named torch`，见
[MinerU #4300](https://github.com/opendatalab/MinerU/issues/4300)。

## 查看状态与定位错误

在**部署 → 实例**查看节点、运行状态和启动/运行日志；在节点或 GPU 详情查看显存
与利用率。网关请求记录和令牌用量用于核对客户端是否实际调用了所选模型，详见
[查看指标与检索日志](monitor-and-logs.md)。

| 现象 | 检查方法 |
|---|---|
| 401 | 检查 `MINERU_MODEL_VLM_API_KEY`（2.7.6 为 `MINERU_VL_API_KEY`）是否为有效的推理服务令牌 |
| 模型不存在或模型选择错误 | 比对 `/v1/models` 与 `MINERU_MODEL_VLM_MODEL`（2.7.6 为 `MINERU_VL_MODEL_NAME`），不要依赖列表的第一项 |
| 提示 `conflicts with model.vlm` | 取消旧变量 `MINERU_VL_API_KEY` 和 `MINERU_VL_MODEL_NAME` |
| 503 | 查看实例是否仍在启动、已休眠或节点离线 |
| logits processor 导入失败 | 查看模板资产下载、摘要校验和挂载日志，确认使用配套 vLLM 镜像 |
| 请求成功但没有正确的 Markdown | 查看 MinerU 客户端日志及输出目录，核对固定的客户端版本与输入 PDF |
| 显存不足 | 调整并发、GPU 资源或上下文长度；在实例日志定位具体阶段 |

## 接口与适用范围

这条配方复用现有 [OpenAI 兼容网关](../reference/openai-gateway.md)，不新增 PDF
上传、解析任务管理或结果下载接口。平台的模型运行日志与客户端的 PDF 解析日志
分别保留在各自环境中。

参考 [MinerU2.5-Pro 模型说明](https://huggingface.co/opendatalab/MinerU2.5-Pro-2605-1.2B)
和 [MinerU 的远程 VLM 配置](https://opendatalab.github.io/MinerU/zh/usage/model_source/)。
