# 八卡 P800 OAM 的 Flash 档

本目录提供可选 schema 3 导入包（2 个模型、4 个规格）。可用 `go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-flash-256k/catalog --output /tmp/oam-flash.tgz` 生成导入包，在**推理模板 → 导入**上传。各档均使用 Docker、八张 96 GiB OAM、总 TP8/PP1 和 16 GiB 共享内存。以下性能记录均来自单机八卡。

## 镜像与摘要（Qwen3.8-Flash-Next）

两个 Qwen3.8-Flash-Next 规格均使用原生镜像 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r4`（2026-12-29 已在华为云 SWR 完成无凭据 OCI v2 manifest `GET` 与 config/layer blob `HEAD` 校验，HTTP 200，manifest 摘要 `sha256:4e0e0e9d14272f0a47f70a2cb012d36c7c57c8c96aef2cd92dc6c90d4c9d994a`，config 摘要 `sha256:d6e87f89ee6545626cb8b7cf89946d4334b867d8739edfb09b6a011633fc8193`）。两档均保留 `--no-enable-prefix-caching`（真机已确认：在 `r3`/`r4` 上开启前缀缓存会触发 `SHORT_CONV` 断言）。

## 运行 Qwen3.8-Flash-Next

在模型卡选择以下任一单机八卡原生 `r4` 规格，配已就位的本地 BF16 权重（revision `de4b8e4d43b917e7706784d8bb445c9af86a3540`）和一台有八张空闲 96 GiB OAM 的 Docker 节点：

- **Non-MTP 分段图档**（`bf16-vllm-kunlun-oam-tp8-piecewise-r4`，默认匹配档）：`PIECEWISE` `[1, 2, 4, 8, 16, 32]`，启用已验证的 `r4` 运行时性能钩子（`Q38_DISABLE_QSA=1`、`ENABLE_KUNLUN_PERF_PATCHES=1`、`KL_OPT_KL_LINEAR=0`、`KL_OPT_KL_LMHEAD=0`、`KL_OPT_FUSED_MOE_DECODE=1`、`KL_OPT_LOCAL_ARGMAX=1`、`KL_OPT_MERGED_GDN_PROJ=0`、`KL_OPT_FUSED_SNR=1`、`KL_OPT_DIRECT_RMS_GATED=1`、`KL_OPT_PACKED_GDN=0`、`KL_OPT_ZERO_ALLOC_NORM=1`、`KL_OPT_FAST_EXP=1`、`KL_OPT_MTP_VERIFIER=0`、`BKCL_SKIP_STREAM_SYNC=0`）。
- **原生 MTP3 档**（`bf16-vllm-kunlun-oam-tp8-mtp3-r4`，声明 `require_spec_name: true`，需在部署时显式按规格名选择以避免与 Non-MTP 默认档冲突）：在上述环境变量基础上将 `KL_OPT_MTP_VERIFIER=1` 并设 `KL_OPT_MTP_FULL_GRAPH=0`，配置 `--speculative-config '{"method":"mtp","num_speculative_tokens":3}'` 与 `FULL_AND_PIECEWISE` `[1, 2, 3, 4, 6, 8, 12, 16, 24, 32, 48, 64]`，直接由原生 `r4` 镜像支持，无需定制 `r3-mtp3` 镜像。

### 真机验证记录（2026-12-28，单机 8× 96 GiB P800 OAM，原生 `r4` 零挂载）

- **环境快照与测量路径**：
  - **硬件与驱动 / SDK**：单机 8× 昆仑芯 P800 OAM（96 GiB HBM3/卡，总 768 GiB，XLink）；宿主机驱动 `5.42.0.0`、XPU-RT `5.42.0`；容器内 XRE SDK `5.0.21.46`、`vLLM 0.25.1`（`vLLM-Kunlun`）。宿主机 Linux 内核版本在 2026-12-28 归档 JSON 中**未记录（未知）**。
  - **发压端点**：压测脚本**直连**本机容器引擎 HTTP 端点（`/v1/chat/completions` SSE 流式接口与 `/metrics` Prometheus 抓取），**未经过** GPUWorks API 网关。
- **负载与统计口径（遵循 `docs/dev/benchmark-reporting-standard.md`）**：
  - **负载参数与 token 来源**：随机合成提示词，目标 `ISL=1024 / OSL=256`，`ignore_eos=true`（固定长度诊断负载，不与自然停止负载混比），`temperature=0.0`（greedy），无重试。全部 token 计数均取自**服务端 `usage`**（`prompt_tokens` / `completion_tokens`，非本地估算）：实测单请求输入 `1,078–1,150` tok（中位 `1,095.5–1,103.5`），输出固定 `256` tok（全部请求 `finish_reason="length"`），单请求上下文峰值 `1,389–1,406` tok。
  - **延迟与吞吐口径**：下述 `TTFT` / `TPOT` 均为有效样本的 **P50（中位数）与 P99**（`ttft_valid_n = tpot_valid_n = N`，`tpot_excluded_n = 0`），**非算术均值**（均值未导出，标注未知）。vLLM 侧 `first_content_p50_ms` 未单独记录（`null`，未拆分 reasoning 与首可见正文）。单用户解码交互速度 `tok/s/u` 由 `1000 / TPOT_P50(ms)` 推导（不含 TTFT，不同于墙钟总吞吐除以并发）；总吞吐 `agg tok/s` 为墙钟窗口观测值（`out_toks_sum / wall_s`）；`accept_len`（`vllm_spec_mean_accept_len`）与 `accept_rate`（`vllm_spec_accept_rate`）为引擎上报 Prometheus 计数器，非 chunk 推导比例。小样本说明：`C=1` 时 `N=4`（P99 等同 4 样本最大值），且为单次扫描未测多次重复波动。
  - **前缀缓存核验**：两档均启用 `--no-enable-prefix-caching` 关闭前缀缓存；服务端 `usage` 未上报缓存字段（`usage_cache_reported = 0`，`usage_cache_unknown = N`，上报覆盖率 `0%`），前缀缓存未启用（N/A）。
- **Non-MTP（`bf16-vllm-kunlun-oam-tp8-piecewise-r4`，`2026-12-28T16:45:30Z`，零挂载，共 `52/52` 成功、`0` 错误）**：
  - `C=1`（`N=4/4`，`0` 错误，`wall=44.775 s`）：`22.87 agg tok/s`，推导 `23.64 tok/s/u`，`TPOT P50/P99 = 42.31 / 42.46 ms`，`TTFT P50/P99 = 382.7 / 438.3 ms`。
  - `C=16`（`N=16/16`，`0` 错误，`wall=15.897 s`）：`257.66 agg tok/s`，推导 `18.97 tok/s/u`，`TPOT P50/P99 = 52.73 / 59.13 ms`，`TTFT P50/P99 = 2,372.9 / 3,307.6 ms`。
  - `C=32`（`N=32/32`，`0` 错误，`wall=19.955 s`）：`410.52 agg tok/s`，推导 `16.29 tok/s/u`，`TPOT P50/P99 = 61.39 / 73.69 ms`，`TTFT P50/P99 = 4,181.4 / 5,783.3 ms`。
- **MTP3（`bf16-vllm-kunlun-oam-tp8-mtp3-r4`，`2026-12-28T17:03:30Z`，零挂载，共 `68/68` 成功、`0` 错误）**：
  - `C=1`（`N=4/4`，`0` 错误，`wall=28.211 s`）：`36.30 agg tok/s`，推导 `38.01 tok/s/u`，`TPOT P50/P99 = 26.31 / 29.37 ms`，`TTFT P50/P99 = 455.9 / 542.1 ms`，引擎上报 `accept_len = 2.45`（`accept_rate = 0.4833`）。
  - `C=8`（`N=16/16`，`0` 错误，`wall=22.064 s`）：`185.64 agg tok/s`，推导 `27.86 tok/s/u`，`TPOT P50/P99 = 35.90 / 44.07 ms`，`TTFT P50/P99 = 1,183.5 / 1,919.3 ms`，引擎上报 `accept_len = 2.303`（`accept_rate = 0.4344`）。
  - `C=16`（`N=16/16`，`0` 错误，`wall=13.680 s`）：`299.42 agg tok/s`，推导 `25.85 tok/s/u`，`TPOT P50/P99 = 38.68 / 48.69 ms`，`TTFT P50/P99 = 2,692.7 / 3,840.4 ms`，引擎上报 `accept_len = 2.401`（`accept_rate = 0.4669`）。
  - `C=32`（`N=32/32`，`0` 错误，`wall=47.101 s`）：`173.92 agg tok/s`，推导 `6.05 tok/s/u`，`TPOT P50/P99 = 165.25 / 175.29 ms`，`TTFT P50/P99 = 4,847.9 / 10,082.5 ms`，引擎上报 `accept_len = 2.389`（`accept_rate = 0.4628`）。提示：MTP3 适用于中低并发（`C<=16`）；高并发（`C=32`）下吞吐与 TPOT 劣化，建议使用 Non-MTP 档（`410.52 agg tok/s`）。
- **4/4 严格功能与稳定性门禁（两档均 4/4 PASS）**：
  1. **Gate 3A（`tool_call`）**：单条结构化工具调用请求返回合法 JSON 参数（工具 `get_cluster_telemetry`），`finish_reason="tool_calls"` 且 `err=null`。
  2. **Gate 3B（`race_16x`）**：16 路并发同前缀 greedy（`temperature=0.0`）请求 `16/16` 成功且逐字节一致（`unique=1`，输出 `"1591"`）。
  3. **Gate 3C（`cancel_8x_math_16x`）**：8 路流式中断取消（`cancelled=8`）与 16 路精确算术校验并发隔离，`16/16` 精确通过。
  4. **Gate 3D（`zero_leak`）**：排空后 Prometheus 指标确认 `num_running=0.0`、`num_waiting=0.0`、`kv_usage_gauge=0.0`（无残留请求与 KV 泄漏）。

已安装过的旧用户档位（如 `bf16-vllm-kunlun-oam-tp8-piecewise-r2`）及其部署会保留。确认新部署流式回复正常且无部署引用旧档位后，可在推理模板的规格详情中删除旧档位。需要双机各四卡定制镜像时，可通过[独立模板工具](../kunlun-flash-next-tp8/README.md)绑定已验证的镜像摘要。

## 运行 GLM-5.3-Flash

**运行 GLM-5.3-Flash**（`kunlun-oam-tp8-moe-w8a8-mtp4-256k` 与 `kunlun-oam-tp8-moe-w8a8-mtp4-256k-two-host`）时，将原版 BF16 目录以本地模型 ID `GLM-5.3-Flash-BF16` 登记。模板中的 `registry.example.invalid/gpuworks/glm53-w8a8:v2` 是站点定制镜像占位符：MTP4、聊天模板、图捕获和加载时的 MoE 专家量化依赖站点自备的定制 W8A8 镜像，运维人员须通过站点拉取源规则或在部署表单中替换为带 manifest 摘要（`@sha256:...`）的实际镜像引用。历史单机 8× 96 GiB P800 OAM 现场记录（64 序列槽、每批 8,960 token，8 并发下 80/80 成功，观察总输出 105.01 tok/s，12 并发以上吞吐回落）未保留原始测试日期、输入/输出 token 长度分布及 TTFT/TPOT 分位，相关维度标注为未知，不可直接与受控压测横向比较。双机各四卡档仍待实机验证，两端需准备相同摘要镜像和权重，使用 host-RDMA 网络，并核对设备初始化屏障按每机四个进程运行。262,144 是配置的上下文上限，长文质量仍需验证。
