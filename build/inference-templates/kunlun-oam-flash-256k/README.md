# 八卡 P800 OAM 的 GLM-5.3-Flash 档

用 `go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-oam-flash-256k/catalog --output /tmp/oam-flash.tgz` 生成导入包，在支持 schema 4 的控制端上传。该档使用 Docker、八张 96 GiB OAM、总 TP8/PP1 和 16 GiB 共享内存。以下性能记录均来自单机八卡。

**运行 GLM-5.3-Flash** 时，将原版 BF16 目录以本地模型 ID `GLM-5.3-Flash-BF16` 登记。MTP4、聊天模板、图捕获和加载时的 MoE 专家量化依赖定制镜像 `glm53-w8a8-v2`。现场单机八卡使用 64 序列槽、每批 8,960 token，8 并发下 80/80 成功，总输出 105.01 tok/s。12 并发以上吞吐回落。262,144 是配置的上下文上限，长文质量仍需验证。
