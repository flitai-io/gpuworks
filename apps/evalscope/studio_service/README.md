# evalscope_studio：Eval Studio 后端

设计与契约：[design.md](../../../../artifacts/work/2026-10-21-apps/eval-studio/design.md)、
[api.md](../../../../artifacts/work/2026-10-21-apps/eval-studio/api.md)（**接口以它为准**）。
本包挂在补丁后的 EvalScope 服务上（不改上游源码），只依赖镜像里已有的 Flask / Pydantic 2 / PyYAML / requests。

## 运行

```bash
evalscope-studio serve --host 0.0.0.0 --port 9000 --outputs /data/outputs   # 等同 evalscope service + studio
python -m evalscope_studio serve ...                                         # 未安装 console script 时
```

`--outputs` 同时写入 `EVALSCOPE_OUTPUT_DIR`（在 import EvalScope 之前），原版的任务列表、日志、停止、报告接口与 studio
看到同一个输出根目录。环境变量见 `evalscope_studio/settings.py` 文件头（`EVALSCOPE_UI_DEFAULT`、`EVALSCOPE_STUDIO_DIR`、
`EVALSCOPE_STUDIO_MAX_PARALLEL`、`EVALSCOPE_STUDIO_SANDBOX_POOL`、`EVALSCOPE_STUDIO_SCORER_TIMEOUT`、`EVALSCOPE_STUDIO_STATIC_DIR`、`EVALSCOPE_STUDIO_IMAGE_REVISION`、
`EVALSCOPE_STUDIO_IMAGE`、`EVALSCOPE_STUDIO_BUNDLED_DATASETS`）。`serve` 建应用前把镜像内置的数据集补种进 `MODELSCOPE_CACHE`（`offline/bundle.py`）。

离线工具（镜像 README §6.1、§6.2）：

```bash
evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz   # 缓存包，给离线环境导入
evalscope-studio bundle-datasets --lock ../datasets-bundled.lock.json --out /opt/evalscope/datasets-bundled  # 镜像构建用
```

## 包结构

```
evalscope_studio/
├── cli.py  __main__.py         evalscope-studio serve / prepare-offline / bundle-datasets
├── offline/                    离线使用：bundle.py（内置数据集清单、启动补种）、prepare.py（准备包）、build.py（锁文件与镜像构建）
├── app.py                      mount(app)：注册蓝图、根路径跳转、原版页注入、准备库目录、接线库模块、启动调度器
├── settings.py  context.py     环境变量；StudioContext（app.extensions['evalscope_studio']，current_ctx()）
├── errors.py                   StudioError 与通用错误码（api.md §0.2）
├── ids.py                      ID 形状、名称规则、now_iso()
├── platform.py                 平台默认端点/key、沙箱探测、数据集特性（包补丁 service.utils）
├── endpoint_service.py         端点校验、公开视图（不含 key）、模型列表缓存、ModelRef → 地址/key
├── openai_probe.py             /models 与 1-token chat 连通性测试
├── netproxy.py                 端点代理（跟随节点 / 指定 / 直连）：路线判定、凭据 0600、评测子进程里给 httpx 挂载代理
├── hooks.py  library_b.py      任务核心 ↔ 库模块的约定（LibraryProvider）与后端 B 的接线
├── references.py               库对象被谁引用（删除时 409 studio.in_use）
├── suites/                     内置评测套餐 builtin.yaml 与派生字段（requires/estimate/available）
├── ui.py  ui_assets/           /studio/ 静态页（无构建产物时占位页）、classic-link.js 兜底
├── api/                        Flask 蓝图 /api/v1/studio，每资源一个模块（自动发现）
│   ├── _bp.py                  蓝图、写请求守卫（X-Studio-Client、Content-Type）、未知路由/405、错误处理
│   ├── _common.py              body()/respond()/分页/布尔与整数查询参数/require_revision()
│   └── info endpoints models catalog compile suites templates tasks
├── schemas/                    Pydantic 契约模型（每资源一个模块）+ export.py（JSON Schema 导出）
├── store/                      文件库：fs.py（原子写、exclusive create、safe_join、DirLock）、collection.py（revision）、
│                               layout.py（VERSION/迁移）、secrets.py（0600 key）
├── preview/                    题目预览与输入长度（api.md §14）：units（spec → 单元）、render（子进程里由 EvalScope 渲染请求）、
│                               tokenizers（/tokenize → 本地分词器 → 估算）、jobs（spawn 任务、进度、取消）、cache、stats、service
└── runner/                     compile.py（spec → TaskConfig）、builtin.py（内置基准事实）、creation.py（单个/批量建任务）、
                                taskstore.py（studio_task.json、状态推导/恢复规则）、scheduler.py、launch.py（解析 key）、
                                worker.py（子进程入口）、views.py（摘要/详情/进度）
```

## 与库模块（后端 B：自定义基准、评分、插件、结果）的接线

B 的模块（`benchmarks/`、`scoring/`、`plugins/`、`results/`、`api/{benchmarks,scoring,results,custom_routes}.py`、`_compat.py`）
只经 `_compat.py` 与核心交互。`library_b.install(ctx)` 在 `mount()` 里（注册蓝图之前）完成全部接线，B 不在树里时自动跳过：

| 方向 | 内容 | 实现 |
|---|---|---|
| 核心 → B | `_compat.library_dir/outputs_dir/scorer_timeout` | 指向本 app 的 `Settings` |
| 核心 → B | 钩子 `resolve_model(ref, api_keys)` | `endpoint_service.resolve`（平台默认 key 只给平台引用；`per_run` 缺 key → `task.api_key_required`），返回 `{api_url, api_key, model, headers}` |
| 核心 → B | 钩子 `task_dir`、`read_task`、`list_tasks` | `runner.taskstore` 记录 + 推导出的 `status`（含 `interrupted`） |
| 核心 → B | 钩子 `references_to(kind, id)` | `references.used_by`（模板/草稿 + queued/starting/running/stopping 任务） |
| 核心 → B | 路由、守卫、错误形状 | `register_custom_routes(bp)` 挂到核心蓝图；`X-Studio-Client`/Content-Type 由 `_bp.py` 检查（`POST /benchmarks/uploads` 在 `MULTIPART_ENDPOINTS`）；B 抛的 `_compat.StudioError` 按同名字段转成 api.md §0.2 形状 |
| B → 核心 | 编译 | `compile.py` 对每个基准调 `benchmark_entry`，裁判调 `judge_entry`（`model_ref` 在启动时解析成 `judge.models[].api_url/api_key`），`plugins_summary` 给 `/compile.plugins` |
| B → 核心 | 快照/漂移 | 建任务时 `build_snapshot(spec, <task>/studio_snapshot)`，返回的 revisions 存进 `studio_task.json.snapshot`；详情页 `library_drift(snapshot)` |
| B → 核心 | 子进程 | worker 在 `run_task` 前调用 `plugins.snapshot:load_plugins(snapshot_dir)`（每个任务都调） |
| B → 核心 | 目录与清理 | `/catalog/benchmarks` 的自定义条目用 `store.catalog_entries()`；启动时与之后每小时 `uploads.cleanup_expired(force=True)` |

核心侧的调用都经 `hooks.LibraryProvider`（方法与 B 的函数一一对应，见 `hooks.py` 文件头），`library_b.BLibrary` 是 B 的适配；
`tests/fake_library.py` 按同一契约模拟 B，`tests/test_library_b.py` 在 B 的模块就位时跑真实接线（含 spawn 子进程里的端到端评测与续跑）。

新增资源模块：在 `api/` 下新建不以 `_` 开头的模块，`api/_bp.load_routes()` 自动 import；契约模型继承 `schemas.base.StudioModel`
放在 `schemas/`，或像 B 一样放在模块旁边（导出脚本会扫描 `benchmarks/scoring/results/plugins` 下的 Pydantic 模型）。

## 契约导出（给前端生成类型）

```bash
python -m evalscope_studio.schemas.export > ../studio/src/api/generated/contracts.schema.json
python -m evalscope_studio.schemas.export --check ../studio/src/api/generated/contracts.schema.json   # 漂移检查
```

单一 JSON Schema 文档，所有 `StudioModel` 子类在 `$defs` 下按类名导出（`Page<T>` 由前端自定义）。schema 描述的是**响应**：
有默认值的字段在响应里总会出现，所以在 schema 里是必填（`json_schema_serialization_defaults_required`）；只作请求体的模型继承
`StudioRequest`，有默认值的字段可省略。前端 `src/api/types.ts` 以原有类型名重新导出生成的类型；镜像构建时 `export --check`
（模型 → schema）与前端 `npm run drift:ts`（schema → TS）分别守护两半。

## 测试

需要能 import EvalScope 1.14（r3 起的补丁）的环境，即镜像本身（镜像构建的 `test` 阶段就这样跑）：

```bash
docker run --rm -v "$PWD":/src -w /src gpuworks/evalscope:1.14.0-r4 \
    sh -c 'pip install -q pytest && python -m pytest -q'
```

（镜像里没有 pytest；离线时先在有网络的容器里 `pip download pytest` 再挂进去安装，或预先做一个带 pytest 的派生镜像。
挂载的源码优先于镜像里安装的 `evalscope_studio`。前端目录在旁边时 `test_contract.py` 还会检查提交的 `contracts.schema.json`。）
