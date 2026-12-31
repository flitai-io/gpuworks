# 单序列聊天接口

`single_chat.py` 给持有独占解码状态的 callable 模型提供健康检查、模型列表、OpenAI 聊天和 Prometheus 指标。它只依赖运行镜像中的 FastAPI、Pydantic 与 Uvicorn。每个进程只允许一条活跃序列，第二个请求会收到 HTTP 429。

## 构建

此文件随调用方的模板资产打包。使用对应模型目录中的 `build.py`，脚本会把本文件与模型入口写入相同的归档。具体档位、产物路径和真机记录见对应的构建说明。改动本文件后，在仓库根目录用以下命令重建所有引用它的资产，并同步各模板中的大小与 SHA-256。

```sh
for recipe in build/inference-templates/*/build.py; do
    if grep -q 'single_chat.py' "$recipe"; then
        python3 -B "$recipe"
    fi
done
```

## 适配器协议

模型提供 `context` 和 `generate(chat, cancelled)`。先验证消息与上下文，返回输入 token 数，然后每生成一个 token 返回一次文本增量和 EOS 标记。生成线程拥有本次请求的全部状态。客户端断开时，模型在下一次检查 `cancelled` 后释放状态。

仅报告运行请求数与输入、生成 token 总数。没有跨请求前缀缓存，不上报缓存命中指标。
