# Marlin-4B-Dory 模板资产

为 `Dory2ForCausalLM` 提供 PyTorch 单序列推理。快速档位使用两次循环，按层和循环编号隔离注意力缓存、卷积历史和递归状态。每条请求重新创建状态。`chat_template.jinja` 取自模型的固定版本。权重按[上游许可](https://huggingface.co/SimeronAI/Marlin-4B-Dory/blob/2843e608062f494efdaf88d8ddff22ee7bc1a808/LICENSE)另行获取。

## 从仓库根目录重建

```bash
python3 -B build/inference-templates/marlin-4b-dory/build.py
```

产物为 `internal/server/inferencecatalog/seed/catalog/models/simeronai/marlin-4b-dory/assets/marlin-4b-dory.tar.gz`。构建程序使用 Python 标准库，固定归档顺序和时间戳。修改源码后，在同目录模型的 `model.yaml` 中同步档位 `bf16-callable-nvidia-h20-tp1` 的 `size_bytes` 和 `sha256`，再重新导入模板。

## 验证

使用一张 NVIDIA H20-3e 和 `gpuworks/gpuworks-runner:cuda13.2-vllm0.35.0-r1`。先在 GPUWorks 中以此档位新建单卡部署，待健康检查通过，再用部署公开的模型名请求 `/v1/chat/completions`。

入口和 `../single-sequence-chat/single_chat.py` 一起归档。检查非流式回答、流式结束标记、用量统计及 `/metrics`。

使用 [NVIDIA NeMo Automodel 固定测试数据](https://github.com/NVIDIA-NeMo/Automodel/tree/9c5ed96d4a9ffbc7cfd1b2c0f5f1580768c51701/tests/unit_tests/models/dory2/fixtures) 核对算子。逐条重置状态，分别一次输入整段、每次输入 3 个 token 和每次只输入 1 个 token。参考数据包含 1 次和 3 次循环，服务选择的 2 次循环另测缓存一致性。

2026-12-31 通过上述 GPUWorks 单卡部署验证。普通请求、流式计数及长度拒绝后的下一次请求均通过验证。
