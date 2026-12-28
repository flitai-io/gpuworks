# 八卡 P800 OAM 的 Flash 档

本目录提供可选导入包。可用 `go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-flash-256k/catalog --output /tmp/oam-flash.tgz` 生成导入包，在**推理模板 → 导入**上传（schema 3）。各档均使用 Docker、八张 96 GiB OAM、总 TP8/PP1 和 16 GiB 共享内存。以下性能记录均来自单机八卡。

**运行 Qwen3.8-Flash-Next**（`bf16-vllm-kunlun-oam-tp8-piecewise-r2`）时，在模型卡选择「单机 8 卡 · 公开 r2 · BF16 分段图」，选择已就位的本地 BF16 权重和一台有八张空闲 OAM 的 Docker 节点。预览应显示 TP8 和 SWR `xre5.0.21.46-vllm0.25.1-r2`。该档自动设置上下文，关闭 MTP 和前缀缓存，适用于公开 r2 镜像。其中分段图捕获尺寸 `[1, 2, 4, 8, 16, 32]`（用于避免高并发回落 eager）以及 `Q38_GDN_FUSED=1`、`XPU_USE_FAST_SWIGLU=1` 与 BKCL 推理参数是根据 2026-12-25 在单机 8× 96 GiB P800 OAM 上对 `r3-mtp3` 定制镜像的实测调优外推而来，**尚未在公开 r2 镜像上直接复测验证**，上线前须在目标节点用公开 r2 完成冒烟与流式回归。公开 r2 的历史直接实测基线为早期 `[1, 2]` 配置（2026-12-10 单机 8× 96 GiB P800 OAM，每条 4,096 输入、1,024 输出：C1 观察总输出 14.12 tok/s，10/10 成功；C2 为 24.69 tok/s，20/20 成功）。

已安装过的 Flash-Next dense/MTP3 用户档位及其部署会保留。若旧部署使用公开 r2 并在首条聊天返回 `missing Mamba copy functions for MambaAttentionBackendEnum.SHORT_CONV`，请新建公开 r2 档部署，核对流式回复后再处理旧部署。确认没有部署引用后，可在推理模板的规格详情中删除不用的旧档位。需要试用定制镜像时，可通过[独立模板工具](../kunlun-flash-next-tp8/README.md)绑定已验证的镜像摘要。

**运行 GLM-5.3-Flash**（`kunlun-oam-tp8-moe-w8a8-mtp4-256k` 与 `kunlun-oam-tp8-moe-w8a8-mtp4-256k-two-host`）时，将原版 BF16 目录以本地模型 ID `GLM-5.3-Flash-BF16` 登记。模板中的 `registry.example.invalid/gpuworks/glm53-w8a8:v2` 是站点定制镜像占位符：MTP4、聊天模板、图捕获和加载时的 MoE 专家量化依赖站点自备的定制 W8A8 镜像，运维人员须通过站点拉取源规则或在部署表单中替换为带 manifest 摘要（`@sha256:...`）的实际镜像引用。历史单机 8× 96 GiB P800 OAM 现场记录（64 序列槽、每批 8,960 token，8 并发下 80/80 成功，观察总输出 105.01 tok/s，12 并发以上吞吐回落）未保留原始测试日期、输入/输出 token 长度分布及 TTFT/TPOT 分位，相关维度标注为未知，不可直接与受控压测横向比较。双机各四卡档仍待实机验证，两端需准备相同摘要镜像和权重，使用 host-RDMA 网络，并核对设备初始化屏障按每机四个进程运行。262,144 是配置的上下文上限，长文质量仍需验证。
