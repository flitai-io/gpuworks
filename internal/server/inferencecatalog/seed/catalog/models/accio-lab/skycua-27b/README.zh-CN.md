# SkyCUA-27B

**SkyCUA-27B**（`Accio-Lab/SkyCUA-27B`，Apache-2.0）是阿里 Accio 团队与上海交通大学开源的实时**电脑操作智能体（Computer-Use Agent, CUA）**模型。它在冻结的 `Qwen3.8-27B` 视觉语言骨干（`51.77 GiB`）之上叠加 `1.31 GiB` 双速策略头：常规界面操作通过快路径单次前向直接输出结构化动作与坐标，复杂或卡顿步骤则在同一份常驻骨干上切换至显式思维链（vLLM 慢路径）规划并回传短计划。

## 部署档位

| 档位 | 模式 | 硬件要求 | 启动参数 | 实测峰值显存 |
| :--- | :--- | :--- | :--- | :---: |
| `bf16-skycua-nvidia` | 单卡统一双速（`vllm_unified`） | 1 × NVIDIA GPU，算力 ≥ 8.0，单卡显存 ≥ 80 GiB（A100-80G / H100 / H20 / H200 / RTX PRO 6000） | `--fast 0` | 57.7 GiB（H20-3e） |
| `bf16-skycua-split-nvidia` | 双卡快慢分离（`vllm_split`） | 单机 2 × NVIDIA GPU，算力 ≥ 8.0，每卡显存 ≥ 80 GiB | `--fast 0 --slow 1` | GPU 0：56.9 GiB / GPU 1：90% KV 池 |
| `bf16-skycua-ppu` | PPU 单卡统一双速（`vllm_unified` + PLA 加速） | 1 × 平头哥 PPU（ZW810E 96 GiB / ZW-M890P 141 GiB） | `--fast 0` | 59.7 GiB（ZW810E） |
| `bf16-skycua-split-ppu` | PPU 双卡快慢分离（`vllm_split` + 权重 Merge LoRA） | 单机 2 × 平头哥 PPU（ZW810E / ZW-M890P） | `--fast 0 --slow 1 --max-num-seqs 16` | GPU 0：60.2 GiB / GPU 1：85.1 GiB |

## 通过 GPUWorks 网关调用

SkyCUA 提供的是专用 CUA 协议（`/v1/cua/act`、`/v1/cua/info`、`/readyz`、`/healthz`），而非 OpenAI `/v1/chat/completions`。通过 GPUWorks 部署后，网关会在模型专属地址下原样透传这些路由（并统一提供 API Key 鉴权与负载均衡）：

```text
${GPUWORKS_URL}/serve/<模型服务名>/readyz
${GPUWORKS_URL}/serve/<模型服务名>/v1/cua/info
${GPUWORKS_URL}/serve/<模型服务名>/v1/cua/act
```

### 健康与能力查询

```bash
curl -fsS -H "Authorization: Bearer ${GPUWORKS_API_KEY}" \
  "${GPUWORKS_URL}/serve/skycua-27b/v1/cua/info"
```

### Python 调用示例（`skycua.serving.HttpPolicy`）

```python
import io, uuid
from PIL import Image
from skycua.serving import ActRequest, HttpPolicy, ObservationFrame

img = Image.open("screen.png").convert("RGB")
buf = io.BytesIO()
img.save(buf, format="PNG")
frame = ObservationFrame(img.width, img.height, "png", buf.getvalue())

endpoint = f"{GPUWORKS_URL}/serve/skycua-27b"
with HttpPolicy(endpoint, transport="multipart") as client:
    client._client.headers["Authorization"] = f"Bearer {GPUWORKS_API_KEY}"
    req = ActRequest(
        task="Click the blue Save button",
        domain="desktop",           # grounding | desktop | browser | mobile
        observation=frame,
        mode="skycua_dual",         # skycua_fast | skycua_dual | native_think | native_no_think
        episode_id=uuid.uuid4().hex,
        request_id=uuid.uuid4().hex,
    )
    res = client.act(req)
    print(res.route.accepted, [a.to_dict() for a in res.plan.actions])
```

服务端返回归一化 `[0, 1]` 坐标及结构化 GUI 动作（`click`、`double_click`、`right_click`、`drag`、`scroll`、`type`、`key`、`hotkey`、`open_app`、`done` 等），由客户端在目标桌面、浏览器或模拟器上执行动作并回传下一帧截图。

## 实测性能

在 **NVIDIA H20-3e（141 GiB，CUDA 13.0，驱动 580.126.09）** 上使用 `gpuworks/gpuworks-runner:cuda13.0-skycua0.1.0-r1` 实测：

| 模式 | 测试场景 | 命中率 | 模型耗时 | 服务端总耗时 | 峰值显存 |
| :--- | :--- | :---: | :---: | :---: | :---: |
| `skycua_fast` | 1280×720 桌面界面（`Save` / `Cancel` 按钮） | 100% | 886 ms（预热后） | 1,097 ms（预热后） | 57.7 GiB |
| `skycua_fast` | 1024×1024 8×8 Click Grid（10 轮连续点击） | 10 / 10 | — | 1,695 ms P50 | 57.7 GiB |
| `skycua_dual` | 常规步骤保持走快路径（`fast`） | 100% | 1,576 ms | 2,187 ms | 57.7 GiB |
| `skycua_dual`（`stall`） | 卡顿信号自动升级至慢路径（`native_think`） | 100% | 8,262 ms | 8,839 ms | 57.7 GiB |
| `native_think` | 共享骨干显式思维链推理 | 100% | 7,561 ms | 7,896 ms | 57.7 GiB |
| `vllm_split`（2 × H20-3e） | 并发 2 路 `native_think` + 3 路 `skycua_fast` | 5 / 5 | — | 快路径：1,030 ms（排队 0.3 ms）<br>慢路径：3,109–3,563 ms（排队 0.1 ms）<br>总墙钟：3,573 ms | GPU 0：56.9 GiB<br>GPU 1：123.8 GiB |

在 H20-3e 上快路径相比显式思考快 **8.5×**（`886 ms` vs `7,561 ms`）；双卡 `vllm_split` 模式下，快路径请求完全不会被并发慢思考阻塞，独立异步 vLLM 慢路径卡还将慢思考延迟缩短了 **2.2×**（`3.1–3.6 s` vs `7.9 s`）。在 BF16 算力更高的 H100 / H200 / RTX PRO 6000 上，快路径延迟会按算力比例进一步降低。

在 **平头哥 PPU-ZW810E（96 GiB HBM，HGGC 13.0，PPU SDK 2.2.1）** 上使用 `hggc13.0-skycua0.1.0-r1`（内置平头哥原生 CUDA `PLA FlashQLA` 线性注意力、BF16 `addmm` / 权重合并 LoRA 与融合 CUDA `rms_norm`）实测：

| 模式 | 测试场景 | 命中率 | 模型耗时 | 服务端总耗时 | 峰值显存 |
| :--- | :--- | :---: | :---: | :---: | :---: |
| 单卡 `bf16-skycua-ppu`（`skycua_fast`） | 1280×720 桌面界面（预热后） | 100% | 706 ms | 717 ms | 59.7 GiB |
| 单卡 `bf16-skycua-ppu`（`skycua_fast`） | 1024×1024 8×8 Click Grid（10 轮） | 10 / 10 | 843 ms | 870 ms（P95 870 ms） | 59.7 GiB |
| 单卡 `bf16-skycua-ppu`（`native_think`） | 共享骨干显式思维链推理（含前缀缓存） | 100% | 5,030 ms | 5,041 ms | 59.7 GiB |
| 双卡 `bf16-skycua-split-ppu`（`skycua_fast`） | 1280×720 桌面界面（快卡 Merge LoRA） | 100% | **667 ms** | **678 ms** | GPU 0：60.2 GiB |
| 双卡 `bf16-skycua-split-ppu`（`skycua_fast`） | 1024×1024 8×8 Click Grid（10 轮） | 10 / 10 | **801 ms** | **828 ms**（P95 831 ms） | GPU 0：60.2 GiB |
| 双卡 `bf16-skycua-split-ppu`（并发压测） | 同时 2 路 `native_think` + 3 路 `skycua_fast` | 5 / 5 | 快路径：667–727 ms<br>慢路径：4,546–4,548 ms | 总墙钟：4,727 ms | GPU 0：60.2 GiB<br>GPU 1：85.1 GiB |

## 已知限制

- **专用 CUA 接口协议**：服务端仅暴露 `/v1/cua/act` 等动作接口，不提供 OpenAI `/v1/chat/completions`，因此不支持通用对话客户端或控制台对话 Playground 直接对话。
- **单卡 BF16 约束**：上游 `Qwen35Backend` 强制 `TP=1` 且不支持权重定量化，每个 worker 需要至少一张 80 GiB 及以上显存的 NVIDIA GPU 或 96 GiB 及以上显存的平头哥 PPU。
- **首次冷启动编译**：新容器首次启动时会由 FlashInfer / Triton / PPU ALINPU 即时编译对应架构内核，`/readyz` 就绪前可能需要数分钟；模板已挂载持久化缓存目录，二次重启约 1.5–2 分钟即可就绪。
