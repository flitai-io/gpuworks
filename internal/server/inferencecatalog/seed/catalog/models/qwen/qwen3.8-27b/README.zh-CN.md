# Qwen3.8-27B

## V100（1CatRT 2.0）

2026-12-21 在 4 × Tesla V100-SXM2-32GB（NVLink 全互联，驱动 580.178.04）上经 GPUWorks 部署与网关实测，镜像 `cuda12.8-v100-onecat2.0.0-r1`（1CatRT 2.0.0，原 1Cat-vLLM）。单路 decode 为闲聊 / 代码 / 数学三类提示词、512 token 输出、temperature 0 的范围；32 路为每请求 256 token 的合计输出；冷预填为约 6.6K / 26K token 提示词的输入 tok/s（提示词 token ÷ 首 token 时间）；GSM8K 为测试集前 100 题（关闭思考）。

| 卡数 | 单路 decode（tok/s） | 32 路合计（tok/s） | 冷预填 8K / 32K（tok/s） | GSM8K | 说明 |
| ---: | ---: | ---: | ---: | ---: | --- |
| 4 | 256–432 | 1,309 | 5,411 / 5,083 | 95/100 | `nvfp4-onecat-v100`；QUASAR QAT NVFP4，256K 上下文，KV 约 159 万 token |
| 1 | 93–153 | 219 | 1,467 / 1,392 | 95/100 | `nvfp4-onecat-v100`；同上，单卡；4 路以上合计封顶约 220 tok/s |
