# EvalScope 补丁镜像

应用「EvalScope 模型评测」默认使用的镜像：PyPI 正式版 `evalscope[service,perf,ifeval,ifbench,sandbox]`（不装 torch），
叠加 `patches/` 里的补丁，并带上我们自己的 Eval Studio（`studio/` 前端、`studio_service/` 后端包，r4 起）。设计依据见
[应用计划](../../../artifacts/work/2026-10-21-apps/plan.md)「EvalScope 补丁镜像」一节与
[Eval Studio 设计](../../../artifacts/work/2026-10-21-apps/eval-studio/design.md)。

补丁是通用功能、可上游化：代码里不出现本平台的名字，只通过环境变量接入。合入上游后停止自建，
应用目录改指上游镜像（Eval Studio 是独立的包，不改上游源码，可装在任何 1.14 镜像上）。

## 超集原则（D8）

补丁镜像必须是上游原版的**超集**：只做加法，不删除、不隐藏、不限制任何原有页面、字段、接口与
CLI。具体到这几个补丁：

- 列表外的模型名照样能手输（`<input list>` + `<datalist>` 只是建议）；预填的地址可以改、可以清空；
- 用户填写的地址、key、模型名永远优先于默认值；
- 环境变量不设时，服务与界面的行为和原版完全一致（有测试覆盖）；
- 原有的同步 `/invoke`、`/resume/invoke` 接口保留不变，新接口都是新增路径；
- 容器里 `evalscope` CLI 原样可用。

## 补丁内容

| 补丁 | 改动 |
|---|---|
| `0001-service-defaults-async-tasks.patch` | 后端 `evalscope/service/` 与 `tests/service/` |
| `0002-web-defaults-async-tasks.patch` | 前端 `evalscope/web/`（含由 Pydantic 模型生成的 `src/api/generated/contracts.*`） |
| `0003-judge-model-defaults.patch` | 裁判模型：后端 `evalscope/service/`、`tests/service/` 与前端 `evalscope/web/src/`，在 0001/0002 之上增量 |
| `0004-datasets-long-tasks-service.patch` | 自定义数据集、数据集缓存与离线检查、表单默认值、运行中任务的活动信息：后端 `evalscope/service/` 与 `tests/service/` |
| `0005-datasets-long-tasks-web.patch` | 同上的前端 `evalscope/web/`（含重新生成的 `contracts.*`），以及「关闭思考」、长任务提示、`?lang=`、单模型预选、表单布局 |
| `0006-service-runner-hook.patch` | `evalscope service` 读 `EVALSCOPE_SERVICE_RUNNER=<模块>:<函数>`，有就交给它起服务（导入失败退回原版）；镜像设为 `evalscope_studio.cli:run_service`，应用目录因此只写 `evalscope service`，上游镜像同一条命令也能跑 |

镜像版本（1.14.0）：`r1` = 0001+0002；`r2` = r1 + 0003（裁判模型）；`r3` = r2 + 0004+0005（数据集与长任务）；
`r4` = r3（补丁不变）+ Eval Studio（默认界面，`evalscope-studio serve`）+ `ifeval`/`ifbench`/`sandbox` extras 与 NLTK `punkt_tab`
（见下文「Eval Studio 与 r4」）；`r5` = r4（补丁不变）+ 离线使用：`evalscope-studio prepare-offline` 准备包、镜像内置快速体检等
约 14 MB 数据集并在启动时补种进缓存、Studio 里缺数据集处给出可复制的准备命令（见 §6.1、§6.2）。

### 1. 默认值（地址、key、模型下拉）

- 环境变量：`EVALSCOPE_DEFAULT_API_URL`（OpenAI 兼容端点的 base URL，如 `http://127.0.0.1:8000/v1`）、
  `EVALSCOPE_DEFAULT_API_KEY`。
- `GET /api/v1/service/defaults` → `{api_url, has_api_key, models}`。`models` 由后端带默认 key 请求
  `{api_url}/models` 得到，失败返回空列表不报错。**key 永不下发浏览器**。
- 评测请求缺 `api_url`、压测请求缺 `url`（仅 `api=openai`，补成 `{api_url}/chat/completions`）时补默认值；
  缺 `api_key` 时补默认 key，但**只在目标地址就是默认端点时**才补，用户填的其他地址不会收到默认 key。
- 前端：评测与压测表单的模型名带下拉（datalist），地址框预填默认值，有默认 key 且目标是默认端点时
  key 框占位显示「已配置默认 key」。
- 代码：`evalscope/service/utils/defaults.py`、`blueprints/service.py`、`blueprints/eval.py`、`blueprints/perf.py`；
  `web/src/hooks/useServiceDefaults.ts`、`components/tasks/TaskFormFields.tsx`、`EvalConfigForm.tsx`、`PerfConfigForm.tsx`。

### 2. 异步发起

- `POST /api/v1/eval/invoke/async`、`POST /api/v1/perf/invoke/async`：请求与同步 `/invoke` 相同，
  立即返回 `202 {"status": "accepted", "task_id": ...}`，后台线程执行（同一 task_id 正在运行时 409）。
- 最终结果（与同步 `/invoke` 的返回体相同）写入 `outputs/<task>/service_result.json`，
  `GET /api/v1/{eval,perf}/result?task_id=` 读取（没有结果时 404）。任务失败、被停止时同时把进度文件的
  `status` 改成 `error`/`stopped`，轮询方能看到终态（包括进度跟踪器还没启动就失败的情况）。
- 前端提交改走异步接口，靠原有的进度轮询拿终态，再读 `/result` 显示结果；服务端没有异步接口
  （404/405）时回退到同步 `/invoke`。

### 3. 任务列表与续跑

- 每个经服务发起的任务在 `outputs/<task>/service_task.json` 记录请求（**所有 `api_key` 字段都被去掉**）
  与 key 来源（用户填写 / 默认 / 无）。
- `GET /api/v1/service/tasks?scope=&status=&limit=`、`GET /api/v1/service/tasks/<task_id>`：扫描输出目录，
  状态 `pending`/`running`/`completed`/`error`/`stopped`/`interrupted`。进度未终结、且进程已不在本服务里的
  任务标为 `interrupted`（服务重启、容器重启后即是如此）。
- `POST /api/v1/eval/resume/invoke/async`：请求体可选，缺省用保存的请求（没有记录时退回评测自己写的
  `configs/task_config.yaml` 快照），按原 `/resume/invoke` 的方式续跑（`use_cache` = 原输出目录）。
  原任务用的是用户自己填的 key 时，续跑必须重新提供 `api_key`（key 从不落盘）。
- 前端任务页下方显示「运行中与已中断的任务」，可「查看」接着看进度和日志，已中断的评测可一键「续跑」
  （需要 key 时在状态面板里填写）。关掉标签页再打开、容器重启后都能看到。
- 注意：同一输出目录里由别的进程（例如另起的 CLI）正在跑的任务，在本服务看来也是「已中断」。

### 4. 裁判模型（0003）

EvalScope 1.14 用 `TaskConfig.judge`（`JudgeConfig`：`strategy` ∈ `auto`/`rule`/`llm`/`llm_recall`、
`models[]` 每项 `model_id`/`api_url`/`api_key`/`generation_config`…）配置 LLM 裁判；旧的
`judge_strategy` + `judge_model_args` 仍被迁移成 `judge`。服务原本就把请求体整体交给 `TaskConfig`，
补丁只加默认值与表单：

- 前端：评测表单在批大小之后加可折叠的「裁判模型」区块，默认收起、不启用；不启用时请求里没有
  `judge`，与原版逐字段一致。启用后字段与映射：

  | 表单字段 | 请求字段 | 说明 |
  |---|---|---|
  | 启用裁判模型 | 有无 `judge` | 不勾选则不发 |
  | 裁判模型名称（必填） | `judge.models[0].model_id` | `<input list>` + `<datalist>`，选项同 defaults 的 `models`，可手输 |
  | 裁判策略 | `judge.strategy` | `auto`（默认，与上游默认一致）/ `llm` / `llm_recall`；`general_qa` 等按规则打分的数据集要选 `llm` 才会调用裁判 |
  | 裁判 API URL | `judge.models[0].api_url` | 预填默认地址；清空则不发，由后端补 |
  | 裁判 API Key | `judge.models[0].api_key` | 留空不发；目标是默认端点且有默认 key 时占位显示「已配置默认 key」 |
  | 裁判生成参数 (JSON) | `judge.models[0].generation_config` | 可选，须是 JSON 对象；例如关闭 Qwen3 思考：`{"temperature": 0, "max_tokens": 4096, "extra_body": {"chat_template_kwargs": {"enable_thinking": false}}}`（填写后整体替换上游默认的 `{"temperature": 0, "max_tokens": 4096}`） |

- 后端：评测请求（同步、异步、续跑）里的每个裁判模型项（`judge.models` 列表或单个对象、旧
  `judge_model_args`）缺 `api_url` 补默认端点；缺 `api_key` 且该项地址是默认端点时补默认 key，
  外部地址不补；用户填写优先。没有裁判模型项的请求不动。`/api/v1/service/defaults` 不变（裁判与
  被测模型共用同一组默认值）。
- 任务记录：裁判 key 同样不落盘；用过裁判 key 时记录 `judge_api_key_source`（`request`/`default`）。
  续跑时默认 key 自动补回；原任务裁判用的是用户自填 key 时，续跑请求必须重新带上含 key 的 `judge`，
  否则 400（`judge api_key is required to resume this task: send `judge` again with it`）。界面的一键续跑
  暂不提示输入裁判 key，这种任务需经 API 续跑或重新发起。
- 代码：`evalscope/service/utils/defaults.py`（`apply_judge_defaults`）、`blueprints/eval.py`、`utils/tasks.py`；
  `web/src/domain/judge/judgeConfig.ts`、`components/eval/JudgeModelSection.tsx`、`EvalConfigForm.tsx`、
  `components/tasks/TaskFormFields.tsx`（字段组件可换标签与 name）。

### 5. 自定义数据集（0004/0005）

- 环境变量 `EVALSCOPE_CUSTOM_DATASET_DIR`（目录）启用；不设时下列接口都是 404，`/service/defaults` 的
  `custom_datasets` 为 `false`，界面不出现任何新东西。
- 每个子目录是一个数据集，布局与上游 `general_mcq`/`general_qa` 的本地加载一致：选择题
  `<子集>_val.jsonl|csv`（评测）+ 可选 `<子集>_dev.*`（few-shot）；问答 `<子集>.jsonl|csv`。类型按文件名与首行内容推断。
- 接口（`evalscope/service/blueprints/datasets.py`、`utils/custom_datasets.py`、`utils/archives.py`）：

  | 接口 | 说明 |
  |---|---|
  | `GET /api/v1/datasets/custom` | `{root, types, datasets[]}`；每项：`name`、`type`、`local_path`、`subsets`、`files[]`（`name/subset/split/size_bytes/rows`）、`sample_count`、`valid`、`error_count`、`errors[]`（`file/line/message`，最多 50 条）、`multiple_correct`、`updated_at`、`dataset_args`（可直接放进评测请求） |
  | `POST /api/v1/datasets/custom` | multipart：`file`（`.jsonl`/`.csv` 或 `.zip`/`.tar.gz`/`.tgz`/`.tar`）、`type`（`general_mcq`/`general_qa`）、`name`、可选 `subset`（单文件）、`replace=1`。先在暂存目录里逐行校验，有问题 400 `{error, errors[]}` 且不写任何文件；同名文件 409（除非 `replace`），类型不同 409；成功 201 返回该数据集描述（另有 `ignored_files`） |
  | `GET /api/v1/datasets/custom/<name>` | 单个数据集描述 |
  | `GET /api/v1/datasets/custom/<name>/preview?subset=&limit=` | 一个子集评测文件（`<子集>_val`/`_test` 或问答的 `<子集>`）的前几行：`{name, type, subset, file, total, rows[]}`，`subset` 缺省为第一个子集，`limit` 默认 5、最多 50，`total` 为该文件的有效行数，`rows` 为源文件里的原始 JSON 对象（CSV 为列名→字符串）；数据集或子集不存在 404 `{error}` |
  | `DELETE /api/v1/datasets/custom/<name>` | 删除目录（含链接时拒绝） |

- 校验：选择题要有 `question`、从 `A` 起连续的至少两个非空选项（最多 `J`）、`answer` 为已有选项字母（或字母列表，此时
  `dataset_args` 带 `extra_params.multiple_correct`）；问答要有 `query`/`question` 文本或非空 `messages`（每项 `role`+`content`），
  `response`/`answer`/`system` 若有须为文本；JSONL 每行须是 JSON 对象、CSV 不能多列；非 UTF-8、空文件都报错。
- 安全：名称只允许 `[A-Za-z0-9._-]`（≤64，字母数字开头），路径解析后必须在目录内，目录与数据集是链接时拒绝；
  压缩包拒绝绝对路径、`..`、符号/硬链接与设备文件，限制条目数（50000）与解压总量（16 GiB，边拷边计数），
  请求体上限 `EVALSCOPE_DATASET_UPLOAD_MAX_BYTES`（默认 4 GiB，超出 413）。
- 前端：「基准测试」页的「自定义数据集」卡片（列表、上传对话框含格式说明与可下载示例、逐行错误、预览、删除、「去评测」）；
  评测表单的数据集输入框获得焦点即列出 `custom:<名称>`（标「自定义」），选中后按 `dataset_args` 自动生成参数并显示在
  「更多参数 → Dataset Args」里（未手改时文本框显示生成的 JSON）；提交时生成项与手写项按字段合并，**手写优先**；未知或
  格式有问题的自定义数据集、同类型选了两个时在表单里报错。没有 `custom:` 时请求与原版逐字段一致。

### 6. 数据集缓存与离线（0004/0005）

- 实测（gpu3，r2 镜像）：上游内置基准从 ModelScope 加载；`--network none` 时约 16 s 报 `NetworkError`，主机被黑洞（连接超时）时
  每个子集约 67 s 才报 `RequestTimeoutError`，多子集、多数据集叠加更久，错误信息也看不出该怎么办。把
  `modelscope download --dataset <id> --cache_dir <dir>` 得到的 `<dir>/datasets/<org>--<name>/snapshots/master/` 放进
  `$MODELSCOPE_CACHE/datasets/` 后，离线（`--network none`）0.3 s 加载成功（上游先用 `local_files_only` 找 SDK 快照）。
  上游另把处理过的切分存为 `$MODELSCOPE_CACHE/datasets/datasets/<org>_<name>-<hash>/`，也能离线读。
- `EVALSCOPE_DATASET_CACHE_IMPORT=1`：`GET /api/v1/datasets/cache` → `{cache_dir, import_enabled, offline, entries[]
  (dataset_id/kind=snapshot|processed/revision/path/size_bytes), cached_benchmarks[]}`（内置基准按 `_meta` 里的
  `dataset_id` 与缓存对应）；`POST /api/v1/datasets/cache` multipart `file`（压缩包）：不带 `dataset_id` 时是缓存包
  （含 `datasets/` 目录；也接受外面多包一层目录、或只含 `<org>--<name>/snapshots/...`），合并进缓存；带 `dataset_id`
  （+ 可选 `revision`，默认 `master`，`replace=1`）时是一个 `--local_dir` 下载的数据集目录，放到对应快照位置（已存在 409）。
  同样的压缩包安全检查，暂存目录在缓存根下的 `.import-*`，失败不留下文件。导入成功 201 返回
  `{imported[]（导入的数据集 ID）, files（文件数）, cache（导入后的缓存列表，形状同 GET）}`；错误为 `{error}`（400/409/413）。
- `EVALSCOPE_DATASETS_OFFLINE=1`：评测请求（同步、异步、续跑）里每个内置数据集（没给 `local_path`、`dataset_id`
  不是本地路径、`dataset_hub` 为 modelscope）若不在缓存里，立即 400，列出缺的基准与数据集 ID、给出准备命令；并设置
  `HF_HUB_OFFLINE`/`HF_DATASETS_OFFLINE`（仅在未设置时）。`=auto`：同样检查，但只在数据集仓库 4 s 内连不上
  （`HEAD` 端点，结果缓存 60 s）时拒绝。不设时不检查、不探测，与原版一致。
- 前端：「基准测试」页「数据集缓存」卡片（缓存目录、条目、离线模式说明、导入表单、「在能上网的机器上准备数据集」命令），
  每个基准卡片与详情标「已缓存/需下载」并显示数据集 ID；评测表单数据集下拉按「自定义 → 已缓存 → 需下载」排列并带标记。
  `GET /api/v1/service/defaults` 的 `dataset_cache`/`datasets_offline` 决定是否显示。

#### 6.1 离线准备包：`evalscope-studio prepare-offline`（r5）

以前要在能上网的机器上装 modelscope、逐个 `modelscope download`、再手工打包。r5 起镜像自己就是工具：

```bash
docker run --rm -v "$PWD:/out" gpuworks/evalscope:1.14.0-r5 \
  evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz
```

- 参数：基准名（`gsm8k sciq …`，可带 `builtin:` 前缀）与 `--suite`（Eval Studio 内置套餐 id：`quick-checkup`/`chinese`/`math`/`knowledge`/
  `instruction`/`code`，唯一前缀即可，如 `quick`；`all` = 全部内置套餐；可重复）；`-o` 输出（默认 `./evalscope-datasets.tar.gz`）；
  `--include-bundled`（连镜像已内置的也打包，目标环境跑旧镜像时用）；`--cache-dir`（下载到指定目录并保留，默认临时目录用完即删）；
  `--json`（报告输出为 JSON）；`--strict`（有「暂不支持离线」的基准时退出码 1）。
- 解析：基准 → ModelScope 数据集 ID 用的是缓存列表与 `offline_check` 同一张表（`dataset_cache.benchmark_dataset_ids()`，即 `_meta` 的
  `dataset_id`），套餐用 `evalscope_studio/suites/builtin.yaml`；同一数据集只下载一次。
- 下载：ModelScope SDK `dataset_snapshot_download(<id>, cache_dir=<临时目录>)`；打包：只放目录与普通文件（链接按内容存入），布局
  `datasets/<org>--<name>/snapshots/<revision>/...`，正是 `POST /api/v1/datasets/cache` 的缓存包格式（不含 SDK 的 `.lock/`，也不含
解析不了的 `dataset_infos.json`，见 §6.2）；先写
  `<输出>.part` 再改名，失败不留半个包。导入：Eval Studio「数据集 → 内置基准与缓存 → 数据集缓存 → 导入缓存」（数据集 ID 留空），
  或直接 `POST` 该接口。
- 报告逐个基准给出状态，不悄悄丢弃：`included`（大小、文件数）、`bundled`（镜像已内置，跳过）、`unsupported`（不打包并写明原因：
  `no_hub_dataset` 没有 ModelScope 数据集——`general_*`、tau_bench、bfcl_v4、terminal_bench 等需要本地数据或自带环境的 18 个；
  `not_on_modelscope` ModelScope 回 404，即只在 Hugging Face 上，离线准备暂不支持；`not_public_on_modelscope` 401/403 需登录或申请）、
  `failed`（其他下载错误，原文）、`unknown`（不是本版本的内置基准）。另外对评测时还会额外下载别的文件的基准（bird_sql 的
  `minidev.zip`、miniwob、claw_eval 的 GitHub 归档）在 `included` 里注明包里不含这部分。退出码：有 `failed`/`unknown` 为 1，参数错误为 2。
- 实测（2026-10-21，gpu3）：1.14.0 的 257 个带数据集 ID 的内置基准在 ModelScope 上都能列出文件（证据见
  [evidence/studio-offline](../../../artifacts/work/2026-10-21-apps/evidence/studio-offline/README.md)），所以 ds1000、gaia、bird_sql、hmmt 等
  在默认 `dataset_hub=modelscope` 下都能离线准备；`not_on_modelscope` 只在 ModelScope 缺失时出现。用户自己把 `dataset_hub` 改成
  `huggingface` 的评测不在离线检查与准备范围内。
- 界面：缺数据集的地方（向导里因离线不可用的套餐、第 3 步的离线错误、「数据集缓存」卡片、内置基准表每行的复制按钮）都给出这条命令，
  已填好缺的基准与本环境镜像（`GET /api/v1/studio/info` 的 `offline.image`，构建参数 `IMAGE_REF` → `EVALSCOPE_STUDIO_IMAGE`），并说明
  「在能上网的机器上执行 → 回到这里导入」；镜像已内置的基准从命令里去掉并注明。

#### 6.2 镜像内置数据集（r5）

一个全新的离线节点（`MODELSCOPE_CACHE` 指向空的共享存储）要能开箱跑「快速体检」，镜像带一小批 ModelScope 快照（锁文件
`datasets-bundled.lock.json`，实测大小）：

| 基准 | 数据集 | 文件 | 大小 | 用到它的内置套餐 |
|---|---|---|---|---|
| gsm8k | `AI-ModelScope/gsm8k` | 7 | 5.90 MB | 快速体检、数学推理 |
| arc | `allenai/ai2_arc` | 9 | 1.23 MB | 快速体检 |
| ifeval | `opencompass/ifeval` | 4 | 0.21 MB | 快速体检、指令遵循 |
| ifbench | `allenai/IFBench_test` | 4 | 0.10 MB | 指令遵循 |
| math_500 | `AI-ModelScope/MATH-500` | 5 | 0.45 MB | 数学推理 |
| aime25 | `evalscope/aime25` | 4 | 0.03 MB | 数学推理 |
| humaneval | `opencompass/humaneval` | 4 | 0.09 MB | 代码（另需沙箱镜像） |
| ceval | `evalscope/ceval` | 158 | 3.74 MB | 中文能力 |
| cmmlu | `evalscope/cmmlu` | 5 | 2.14 MB | 中文能力 |

合计 13.90 MB（快速体检 7.34 MB），镜像增量约 14 MB。「知识」套餐的 mmlu（`cais/mmlu` 含 auxiliary_train，体量大）与 gpqa_diamond
不内置，用 6.1 准备。

方案取舍（选「启动时补种」）：

- 内置副本放在只读的 `/opt/evalscope/datasets-bundled`（`EVALSCOPE_STUDIO_BUNDLED_DATASETS`；`manifest.json` 记基准 → 数据集 ID），
  布局与缓存相同。`MODELSCOPE_CACHE` 在应用里指向共享存储 `/data/app/datasets`，EvalScope 与 ModelScope SDK 只在那里找。
- 不选「查找回退」（让加载器也去看镜像目录）：要改上游加载链（`_try_modelscope_cached_snapshot` → SDK `local_files_only`）、缓存列表与
  `offline_check` 三处，补丁面大且与上游行为分叉；EvalScope 还会在缓存根下写处理过的切分，只读目录本来也不能当缓存。
- 选「启动时补种」：`evalscope-studio serve`（以及经补丁 0006 进入的 `evalscope service`）在建应用前调用 `offline.bundle.seed()`，把缓存里
  **没有**的快照复制进 `$MODELSCOPE_CACHE/datasets/<org>--<name>/snapshots/<rev>/`。之后加载器、缓存列表、`offline_check`、Studio 的
  「已缓存」标记、套餐可用性看到的都是普通缓存条目，任何一处都不必知道有内置包。
  - 不覆盖：目标快照目录已存在且非空（用户自己导入的、上次补种的、别的实例先到的）就跳过；空目录视为缺失。
  - 原子、可并发：先复制到同级的 `<org>--<name>/.seed-<rev>-<随机>`（在 `snapshots/` 之外，列表与加载器都看不到），再 `rename` 成目标；
    多个实例共用一个缓存同时启动时第一个 `rename` 胜出，其余发现目标已非空即丢弃自己的副本。崩溃留下的 `.seed-*` 超过 10 分钟才清理
    （不会删掉别的实例正在复制的）。复制只拷内容不拷权限位，缓存里的副本对缓存属主可写（之后可以 `replace` 导入）。
  - 缓存不可写（只读挂载、无权限）只记录、不阻止启动：`GET /api/v1/studio/info` 的 `offline.seed_failed` 列出没放进去的快照，「数据集缓存」
    卡片给出提示；这些基准仍按 6.1 准备。
  - 用户删掉某个内置数据集的缓存后，下次启动会再补上。镜像不设 `EVALSCOPE_STUDIO_BUNDLED_DATASETS`（或设为空）即不补种。
- 构建：`bundled-datasets` 阶段运行 `evalscope-studio bundle-datasets --lock datasets-bundled.lock.json --out /opt/evalscope/datasets-bundled`，
  默认从 ModelScope 下载（gpu3 上 GitHub 不通但 ModelScope 可用）；`build.sh` 的 `EVALSCOPE_DATASETS_SOURCE=<目录|prepare-offline 包>`
  改用本地预先下载的副本（目录需含 `datasets/`）。无论哪种来源，每个文件都按锁文件校验大小与 sha256，不一致构建失败并列出文件。
- ModelScope 给部分镜像数据集生成的 `dataset_infos.json` 不完整（特征只有 `{"_type": "Value"}`、缺 `dtype`）：EvalScope 读本地快照时
  `datasets.load_dataset_builder` 解析它抛 `TypeError`，在线时退回 `MsDataset.load` 联网下载所以看不出来，**离线时直接加载失败**。
  gpu3 实测内置的 9 个里 6 个如此（arc、ifeval、ifbench、math_500、humaneval、cmmlu；gsm8k、aime25、ceval 没有这个文件）；去掉该文件后
  `datasets` 从 parquet 读到完整特征，离线加载正常。所以内置包与 `prepare-offline` 的包都不带「装着的 `datasets` 解析不了」的
  `dataset_infos.json`（`offline.bundle.unusable_metadata`；能解析的照常保留），报告与构建输出里注明；锁文件仍按 ModelScope 原样固定全部
  文件，另记 `dropped`，以准备包为来源构建时比较会跳过这些文件。按旧说明手工 `modelscope download --cache_dir` 打包导入的这类数据集
  （r3/r4 的缓存导入）离线同样加载失败、缓存列表却显示「已缓存」：r5 的 `serve` 启动时补种之后顺带检查缓存里的每个快照，删掉这种解析不了的
  `dataset_infos.json`（`offline.bundle.repair_cache`，日志里列出修了哪些）；运行中再导入这种包，要重启应用后才修复，所以请用 `prepare-offline`。
- 版本固定：ModelScope 数据集快照没有可用的提交号，只有 `master`，所以用锁文件逐文件固定内容。要更新内置数据集或增删基准：
  `evalscope-studio bundle-datasets --lock datasets-bundled.lock.json --out /tmp/b --write-lock <基准…>`（在能访问 ModelScope 的镜像里跑），
  审阅锁文件 diff 后提交。
- 代码：`studio_service/evalscope_studio/offline/`（`bundle.py` 补种与清单、`prepare.py` 准备包、`build.py` 锁文件与构建）、`cli.py`。

### 7. 长任务与超时（0004/0005）

- `EVALSCOPE_DEFAULT_TIMEOUT`（秒）、`EVALSCOPE_DEFAULT_MAX_TOKENS`：设了时预填评测表单的「超时」「Max Tokens」
  （`/service/defaults` 的 `timeout`/`max_tokens`；非法值忽略），用户可改可清空；后端不改请求。不设时仍是 60 与空。
- 表单「关闭思考（enable_thinking=false）」：勾选时 `generation_config.extra_body = {"chat_template_kwargs":
  {"enable_thinking": false}}`（1.14 `GenerateConfig.extra_body` 原样传给 OpenAI 兼容服务，vLLM/SGLang 用它控制
  Qwen3 等混合思考模板），默认不勾选、不发送；提示说明它改变评测口径。
- 运行中任务的活动信息：`TaskSummary` 新增 `idle_seconds`（距进度文件最后一次变化，进度追踪器只在样本完成时写文件）、
  `timeout_retries`（日志末尾 64 KiB 里「Attempt n / m failed: … timed out」的次数）、`loading_dataset`（还没有样本完成时
  日志里最后一个「Loading dataset X from …」）。只对 running/pending 的评测给出。状态区据此提示：加载数据集超过 15 s、
  或 2 分钟以上没有样本完成（附 n/total、建议设 Max Tokens/关闭思考/调大超时）、以及超时重试次数。
- 布局：状态卡片在宽屏下 `sticky`，表单的提交按钮固定在视口底部（表单随页面滚动，没有内部滚动区）。
- 其他：`?lang=zh|en` 首次加载时设置界面语言（写入 `evalscope-locale`），用户之后在界面切换的语言优先
  （`evalscope-locale-chosen`）；默认模型列表只有一个时评测与压测表单预选它。

### 8. 时区

镜像基于 Debian trixie 的 `python:3.12-slim`，本身带 `tzdata`；Dockerfile 在缺少时安装并校验 `TZ=Asia/Shanghai` 生效。
容器设置 `TZ=<区域/城市>` 后 Python 的本地时间（日志、`updated_at`、报告时间）即为该时区。

### 9. i18n

新增文案都有中英文（`web/src/i18n/translations/tasks.ts`、`eval.ts`、`form.ts`、`datasets.ts`），由上游的 `keyCoverage` 测试与
`drift:locale` 检查守护。

## Eval Studio 与 r4

- 包：`studio_service/`（Python 包 `evalscope_studio`，命令 `evalscope-studio serve`，只依赖镜像里已有的 Flask/Pydantic/PyYAML/requests，
  `pip install --no-deps`）与 `studio/`（React 前端，构建产物放进 `evalscope_studio/static/`）。说明见各自的 README；HTTP 契约见
  [api.md](../../../artifacts/work/2026-10-21-apps/eval-studio/api.md)。
- `evalscope-studio serve --host --port --outputs` 等同 `evalscope service` 再挂上 `/studio/` 与 `/api/v1/studio/`；镜像默认命令改为它。
  `EVALSCOPE_UI_DEFAULT=studio`（默认）时根路径跳到 `/studio/`，`classic` 时根路径是原版；原版仍在 `/dashboard`，两边互有入口。
  其他环境变量（`EVALSCOPE_STUDIO_DIR`、`EVALSCOPE_STUDIO_MAX_PARALLEL`、`EVALSCOPE_STUDIO_SCORER_TIMEOUT`…）见 `studio_service/README.md`。
  镜像设 `EVALSCOPE_SERVICE_RUNNER=evalscope_studio.cli:run_service`（补丁 0006），所以 `evalscope service` 也带 Eval Studio；
  清空该变量即只有原版界面。
- 依赖补齐：r3 只装了 `evalscope[service,perf]`，IFEval/IFBench（`langdetect`、`emoji`、`syllapy`）与代码沙箱客户端（`ms-enclave[docker]`）
  缺失，快速体检与指令遵循、代码套餐会在运行时失败；r4 装 `evalscope[service,perf,ifeval,ifbench,sandbox]`，构建时 import 校验。
- NLTK `punkt_tab`：BLEU、IFEval、IFBench 用它分句，NLTK 默认在运行时从 GitHub 下载（离线即失败）。`build.sh` 在宿主机取
  `punkt_tab.zip`（`NLTK_PUNKT_TAB` 给本地文件，否则下载；sha256 固定校验），镜像解到 `/usr/share/nltk_data/tokenizers/`（NLTK 默认搜索路径）。
- `GET /api/v1/studio/info` 的 `image_revision` 来自构建参数 `IMAGE_REVISION`（`build.sh` 取 tag 的 `-rN`）；r5 起 `offline.image` 来自构建参数
  `IMAGE_REF`（`build.sh` 传入 `<镜像tag>`，镜像里是 `EVALSCOPE_STUDIO_IMAGE`），推到别的仓库名时界面命令里仍是构建时的名字。

## 测试

构建时（`build.sh` 先构建 `test` 阶段）跑：

- 前端：`npm run lint`、`npm test`（上游全部 vitest 用例 + 补丁新增的 `asyncTasks.test.tsx`、
  `serviceDefaults.test.tsx`、`judgeModel.test.tsx`、`evalFormDatasets.test.tsx`、`datasetManagement.test.tsx`、
  `activityHint.test.tsx`、`localeParam.test.tsx`、`datasetSelection.test.ts`）、`npm run drift`、`npm run build`；
- 后端：`pytest tests/service tests/report/test_report_endpoints.py`（上游 CI frontend workflow 跑的服务端
  用例集合 + 补丁新增的 `tests/service/test_service_defaults_tasks.py`、`test_service_judge_defaults.py`、`test_service_datasets.py`）；
- 安装后冒烟：新接口可用、补丁后的 Web UI 能被服务；
- Eval Studio 前端（`studio-web` 阶段）：`npm run lint`（eslint + prettier）、`npm run typecheck`、`npm test`（vitest + RTL）、
  `npm run drift:ts`（提交的 `contracts.schema.json` → `contracts.ts` 一致）、`npm run build`；
- Eval Studio 后端（`test` 阶段）：`pytest studio_service/tests`（含 spawn 子进程里真实 `run_task` 的端到端用例）、
  `python -m evalscope_studio.schemas.export --check`（Pydantic 模型 → 提交的 schema 一致）、安装后冒烟（`/api/v1/studio/info`、
  根路径跳转、`/studio/` SPA 与资源、原版页注入的入口脚本；r5 起还有：内置数据集与锁文件一致、补种进空缓存后快速体检通过离线检查、
  `info.offline`）。
- 离线相关用例（r5）：`tests/test_offline_prepare.py`（套餐解析；用假的 ModelScope 下载函数生成准备包，再用补丁自己的
  `import_archive` 与 `POST /api/v1/datasets/cache` 真导入，核对文件内容、`offline_check` 由拒绝变通过、Studio `cached` 由假变真；
  404/403/网络错误/无数据集/未知基准逐一报告与退出码；共享数据集只下一次；镜像已内置的跳过与 `--include-bundled`；链接文件按内容打包；
  锁文件往返、内容变化时构建失败、从准备包构建不联网；提交的锁文件覆盖快速体检且小于 20 MB）与 `tests/test_offline_seed.py`
  （空缓存、部分已有且不覆盖用户数据、空目录、重复补种不变、遗留临时目录清理、只读/不可写缓存只报告、6 个 spawn 进程并发补种只成一份、
  补种后 catalog `cached` 与套餐可用性、`/info.offline`、真实起 `python -m evalscope_studio serve` 进程后第一次请求即看到补种结果）；
  前端 `tests/offline.test.ts`、`wizard.test.tsx`、`datasets.test.tsx` 里的离线用例（命令内容、复制到剪贴板、内置基准从命令里去掉、
  补种失败提示、离线错误阻止开始且不再显示 `[object Object]`）。

补丁新增用例覆盖：有默认值 / 无默认值（与原版一致）/ 用户填写覆盖默认值、模型列表获取失败、
异步发起（成功、失败、停止、重复提交）、任务列表（过滤、排序、上限）、中断后续跑（含需重新提供 key、
退回配置快照）；裁判模型：不启用（请求与原版一致）、启用 + 默认值、启用 + 用户填写覆盖、外部地址不带默认 key、
多个裁判与旧 `judge_model_args`、生成参数透传、续跑补回默认 key / 要求重新提供自填 key、表单校验；
数据集与长任务：环境变量不设时接口 404、表单与请求与原版一致、不探测网络；上传成功/逐行错误不写文件/同名冲突与覆盖/类型冲突、
压缩包（带顶层目录、穿越、绝对路径、符号链接、嵌套目录、损坏、超量）、名称穿越、目录里的链接不跟随、手工放入文件的校验；
缓存列表、缓存包三种布局、单个数据集目录导入与覆盖、非法 ID/版本；离线 `1`/`auto`（可达/不可达）与本地路径、自定义数据集放行；
运行中任务的 `idle_seconds`/`timeout_retries`/`loading_dataset`；前端：单模型预选、超时与 Max Tokens 预填与改写、关闭思考映射、
自定义数据集下拉与自动 `dataset_args`、手写优先、未知数据集报错、上传对话框（必填、逐行错误、成功刷新）、预览、删除确认、
缓存导入成功/失败、基准页标记与无特性时不显示、长任务提示、`?lang=` 与用户选择优先。

## 构建

```bash
./build.sh <evalscope版本> <镜像tag>
./build.sh 1.14.0 gpuworks/evalscope:1.14.0-r4

# 国内网络（GitHub 不通：上游源码与 punkt_tab.zip 用本地文件）：
EVALSCOPE_SRC=/path/to/evalscope-1.14.0 \
NLTK_PUNKT_TAB=/path/to/punkt_tab.zip \
PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple \
NPM_REGISTRY=https://registry.npmmirror.com \
EXTRA_TAGS=evalscope-patch:1.14.0-r5 \
./build.sh 1.14.0 gpuworks/evalscope:1.14.0-r5

# 构建机连不上 ModelScope：内置数据集用预先准备的副本（目录含 datasets/，或 prepare-offline 包；都按锁文件校验）：
EVALSCOPE_DATASETS_SOURCE=/path/to/evalscope-datasets.tar.gz ./build.sh 1.14.0 gpuworks/evalscope:1.14.0-r5
```

`build.sh` 把上游 tag 源码（默认下载 GitHub `v<版本>` 归档；`EVALSCOPE_SRC` 可给本地目录或 `.tar.gz`/`.zip`）、
`punkt_tab.zip` 与 `studio/`、`studio_service/`（不含 `node_modules`、构建产物）放进构建上下文，先构建并跑 `test` 阶段，再构建最终镜像。
其他变量见脚本头部注释（`EVALSCOPE_DATASETS_SOURCE`、`PYTHON_IMAGE`、`NODE_IMAGE`、`IMAGE_REVISION`、`BUILDER`、`SKIP_TESTS`、`PUSH`、
`EXTRA_TAGS`）。上下文里还有 `datasets-bundled.lock.json` 与 `datasets-source/`（`EVALSCOPE_DATASETS_SOURCE` 的内容，未给时为空目录）。

`Dockerfile` 多阶段：

1. `source`：解包上游源码，校验 `evalscope/version.py` 与目标版本一致，`git apply patches/*.patch`；
2. `web`：原版前端 `npm ci` → lint → vitest → drift → `npm run build`；
3. `studio-web`：Eval Studio 前端 `npm ci` → lint → typecheck → vitest → drift:ts → `npm run build`；
4. `runtime-base`：`python:3.12-slim` 上 `pip install 'evalscope[service,perf,ifeval,ifbench,sandbox]==<版本>'`（这一层只随版本与 extras 变，
   放在最前以复用构建缓存），再装 tzdata（缺时）与 `punkt_tab`；先确认安装的 `evalscope/service` 与 tag 源码逐字节一致，
   再替换为补丁后的 `service/` 与重新构建的 `web/dist`；最后 `pip install --no-deps` 装 `evalscope_studio`（前端构建产物在包内
   `static/`）。pip 不留缓存，最终镜像不含 node；上游 `LICENSE`、说明改动的 `NOTICE` 与补丁文件放在 `/usr/share/doc/evalscope/`；
5. `bundled-datasets`：在 `runtime-base` 上 `evalscope-studio bundle-datasets` 按锁文件取内置数据集（`datasets-source/` 或 ModelScope）并逐文件校验，
   设为只读（§6.2）；
6. `runtime`：`runtime-base` + `/opt/evalscope/datasets-bundled`，设 `EVALSCOPE_STUDIO_BUNDLED_DATASETS` 与 `EVALSCOPE_STUDIO_IMAGE`；
7. `test`：在 `runtime` 上装 pytest 跑上游服务端测试、补丁测试、studio 的 pytest 与契约检查、两套冒烟。

镜像默认命令：`evalscope-studio serve --host 0.0.0.0 --port 9000 --outputs /data/outputs`，
`EVALSCOPE_OUTPUT_DIR=/data/outputs`，数据集缓存 `MODELSCOPE_CACHE=/cache`、`HF_HOME=/cache/hf`（启动时把内置数据集补种进去）。

## 对新上游版本重做补丁

只跟进 PyPI 正式版，每个版本构建一次。

1. 取新 tag 源码，建一个 git 仓库作为基线：
   `git init && git add -A && git commit -m upstream`；
2. `git apply --3way patches/*.patch`，解决冲突（上游改动大时按本文「补丁内容」逐项重做）；
3. 前端依赖装好后，在 `evalscope/web` 下 `PYTHON=<能 import evalscope 的 python> npm run contracts:generate`
   重新生成 API 契约，再跑 `npm run lint && npm test && npm run drift && npm run build`；
   后端跑 `python -m pytest tests/service tests/report/test_report_endpoints.py`；
4. 重新导出补丁：`git add -A && git diff --cached -- evalscope/service tests > patches/0001-…patch`、
   `git diff --cached -- evalscope/web > patches/0002-…patch`（0003 按同样方式在打完 0001/0002 的基线上单独导出；
   0004/0005 在打完 0001–0003 的基线上，分别导出 `evalscope/service tests` 与 `evalscope/web`）；
5. `./build.sh <新版本> <tag>`，tag 的 `-rN` 从 `r1` 重新计数。

补丁打不上时 `source` 阶段直接失败；安装的 wheel 与 tag 源码不一致时 `runtime` 阶段的 `diff` 失败。
