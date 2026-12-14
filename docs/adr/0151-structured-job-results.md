# ADR 0151: 任务的结构化结果：一份有界的结果文件，存进带类型的表，退出码仍是成败

日期：2026-12-02 · 状态：已接受；补充 [ADR 0146](0146-job-runs-hold-cards-through-their-own-rows.md)、[ADR 0147](0147-job-runs-over-several-nodes.md)

## 背景

ADR 0146 的任务执行只记录退出码与日志，结果由应用自己的页面展示。验收测试这类应用要回答的问题却有平台的形状：哪台机器、哪张卡、哪一项没过；控制台的节点页想显示每张卡最近一次验收的结论，管理员想在执行列表里一眼看到带宽是多少。让平台去解析各应用自己的结果（ADR 0003 删掉的做法）不行；让应用在平台上存任意 JSON 也不行（存储规约禁止通用口袋）。格式见[结果文件](../reference/app-format.md#结果文件)。

## 决策

1. **契约是一份有界的结果文件。** agent 给每次执行（多节点时每个 rank）一个自己的目录挂进容器，设 `GPUWORKS_RESULT_FILE`；任务退出前可以写 schema 1：结论（`pass`、`warn`、`fail`）、一个 headline（`{en, zh}` 标签、数值、单位）、至多 256 项检查（`id`、五个检查状态之一、`entity`（节点、卡或链路，卡用**宿主机**编号）、应用自己的大写码与至多 16 个字符串参数、至多 16 个测量值、`{en, zh}` 标题）。文件至多 64 KiB，字符串至多 256 字节，不认识的键拒绝。JSON Schema 在 `docs/reference/app-result.schema.json`，测试让它与解析代码一致。
2. **agent 只读取与限界，server 校验。** 容器退出后 agent 读文件（只认常规文件、不跟随符号链接，超过 64 KiB 只报 `too_large`），随最终状态上报；server 用 `appspec.ParseResult` 校验，在结束这个 rank 的同一个事务里存进带类型的表：`app_job_run_results`（每 rank 一行：结论、headline 的标签、数值、单位，是否与退出码一致，或者被拒绝的原因与字段）、`app_job_run_checks`（每项检查一行：序号、`id`、状态、实体种类、卡号、码、标题）、`app_job_run_check_values`（参数与测量值）。没有 JSON 列；随执行删除、随执行保留。
3. **退出码仍然是成败。** 文件只是说明。结论与退出码不一致（退出 0 却写了 `fail`，或非 0 却写了 `pass`/`warn`）时照原样记录并标为 `consistent: false`。文件不合格时执行照样按退出码结束，另带警告 `APP_JOB_RESULT_INVALID`（原因与出错的字段）。
4. **读出来的形状。** 一次执行的读取带每个 rank 的完整结果；跨节点执行的 `result` 是各 rank 最差的结论与 rank 0 的 headline。列表只带结论与 headline，按执行 ID 一次读出，没有逐行查询。节点读模型 `GET /api/v1/nodes/{uuid}/job-results` 按卡给出最近一次报告过它的执行的检查，走 `(node_id, created_at)` 索引、读取量有上限。
5. **应用报告宿主机的卡号。** 平台给任务设 `GPUWORKS_GPU_INDEXES`（按容器里看到的顺序的宿主机编号）与 `GPUWORKS_NODE_NAME`，应用报出的卡号与控制台一致。

## 取舍

- **带类型的表，而不是存原文。** 平台要按卡、按节点查询检查，JSON 列做不到也违反存储规约；代价是格式演进要迁移。schema 带版本号，新版本是新的读法。
- **退出码是成败，结果只是说明。** 一份写坏的结果文件不能把一次成功的执行变成失败，也不能让失败看起来通过；代价是两者可能不一致，所以记录并标出来。
- **严格而有界。** 拒绝不认识的键、限制大小与数量，避免应用把平台当作任意存储；代价是应用要按 schema 写。
- **agent 不解析。** 校验只在 server 一处，agent 升级与格式无关；代价是不合格的文件也要传到 server（至多 64 KiB）。

## 后果

- 任务执行的 DTO 多了 `result`、`result_warnings` 与各 rank 的 `result`；节点页能显示每张卡最近一次验收的结论。
- 不写结果文件的任务照旧，平台不要求它。
