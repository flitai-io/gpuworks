# 天数 MR-V100 可选推理目录

用这个包给单机 MR-V100 节点补充 23 个模型的 36 个 vLLM 档位。每张卡至少需要 32 GiB 显存。
单卡有 16 档，双卡有 9 档，四卡有 11 档。具体模型、权重来源和卡数见
[`catalog/models`](catalog/models) 下各模型的 `model.yaml`。

## 打包和导入

从仓库根目录运行以下命令。

```sh
go run ./cmd/gpuworks-pack-catalog \
  --catalog build/inference-templates/iluvatar-mr-v100/catalog \
  --output /tmp/iluvatar-mr-v100.gpuworks-catalog.tar.gz
```

在“推理模板 → 导入”上传这个文件。也可将包作为请求体提交到
`POST /api/v1/inference-templates/import`。导入会保留已有官方模型的元数据和档位。
同名用户档位默认返回冲突，确认要替换时用 `?overwrite=true`。这个包不会随系统安装自动导入。

## 选择档位

- Qwen3-8B 可选单卡或双卡。卡数按单机计算。Agent 通过普通 Docker 授予选中的卡并挂载
  `/usr/local/corex/lib64` 下的驱动库。模板沿用该库路径，设备编号由 Agent 分配。
- 权重源为 `local` 的档位要求预先登记对应的本地权重。例如 Qwen4-35B-A3B 的 W4A8
  双卡和四卡档使用本地量化权重，登记时请将来源 ID 设为 `Qwen/Qwen4-35B-A3B-W4A8`。
  BF16 四卡档使用上游 `Qwen/Qwen4-35B-A3B`。如果旧版已将 W4A8 登记为这个上游 ID，
  请先核实本地文件的精度并更正 W4A8 的来源 ID，再覆盖导入。只改显示名仍会混用权重。
  权重、镜像均需单独准备。
  带 `--trust-remote-code` 的档位会执行模型代码，部署前请核对权重来源和版本。
- GLM-4.7-Flash 的本地 BF16 权重在 32 GiB 卡上需要四卡才符合当前调度预算。
  如果导入过旧包，请停用旧的 `bf16-vllm-iluvatar-mr-v100-local-tp2` 档位。
  同名覆盖不会移除旧名称。使用新的 `bf16-vllm-iluvatar-mr-v100-local-tp4`。
- GLM-4-9B 使用 `/v1/completions`，请求体传 `prompt`。其余档位使用 `/v1/chat/completions`。
  模型声明的最大上下文与档位中为显存预留空间的启动上限分别配置。

## 验证范围

2026-12-10 至 12 日在单机四张 MR-V100 32 GiB、CoreX 5.0.0 环境做过部分档位验证。
当时用厂商运行时和宿主机 SDK 目录挂载。当前目录沿用那批权重和镜像，按主线的普通
Docker 驱动库挂载调整了库搜索路径。下面两个镜像均按摘要固定。

- Qwen4 系列使用 `dev-community-acr-registry.cn-shanghai.cr.aliyuncs.com/dev-community/vllm-iluvatar@sha256:14f35bd3a4c85b2972c22c3be98c5d6a809cc9a75b160993f11d70c8e30a2022`。
- 其余模型使用 `registry.iluvatar.com.cn:10443/release/vllm@sha256:7efd5d69061dfa8462c6578e95e5706c4e90097fedee888dc927d389c9ca66fa`。

当前版本的离线测试覆盖目录导入、卡型筛选、四张空闲卡的单机调度及启动参数解析。镜像启动、
设备隔离、模型加载与推理需在目标节点逐档验证。可用以下命令重跑目录测试。

```sh
go test -count=1 -run '^TestIluvatar' ./internal/server/api
```
