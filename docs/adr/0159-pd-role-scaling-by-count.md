# ADR 0159: PD 角色按数量扩缩，排水截止时间落库，满卡切换时为新实例保留释放的卡

日期：2026-12-24（2026-12-31 实施修订） · 状态：已接受，实施中

起因：[issue #929](https://github.com/flitai-io/gpuworks/issues/929)。沿用 [ADR 0028](0028-pd-disaggregated-deployment.md)（PD 是一个部署加实例角色）、[ADR 0033](0033-replica-level-lifecycle.md)（`draining`）、[ADR 0043](0043-health-by-probe-not-rules.md)（监控只给事实）、[ADR 0047](0047-pd-request-breakdown.md)（PD 请求阶段观测）、[ADR 0058](0058-scheduling-center-acts-through-operator-orders.md)（server 不按负载扩缩）与 [ADR 0173](0173-native-compute-containers.md)（整卡统一账本）。

## 背景

输入与输出的比例随时段变化时，PD 部署需要分别调整 prefill（P）与 decode（D）的数量。按负载决定何时调整属于外部控制器。平台要给它能反复、安全调用的接口。`PUT /deployments/{id}/pd` 已能在线调整各角色的实例，但不适合这样用：

- 请求是一个角色的整份实例列表，不带版本。调用方读取之后别人的修改会被覆盖。
- 排水上限固定 5 分钟，计时在内存里。到时与排空在事件里没有区别。
- 只能按节点或固定的卡间接选择缩掉哪个实例，同一节点上未固定卡的几个分不开，也不看在途负载。
- 满卡时，自动放置的“减一个 P、加一个 D”被 409 拒绝：退出的 P 仍算占着卡。
- 除 P 的平均排队数外，信号要由调用方按角色汇总，部署级的 `stale` 也看不出某个角色停止上报。

## 决策

1. **新增 `PUT /api/v1/deployments/{id}/pd/scale`，按数量、可同时改两个角色。** 请求体为 `roles.<role>.{from,to}`，可选 `drain_timeout_seconds`、`remove`（要缩掉的实例 UUID）、`reason`。
   - 所有角色都已等于 `to` 时返回 200、不做改动（并标记审计未变更），重试因此安全。所有角色都等于 `from` 时执行。其他情况一律 409，什么都不写。
   - 权限是 `deployments.operate`，与 `PUT /replicas` 相同；在平台禁止增长状态下允许缩容及卡数不增加的 P↔D 切换。`reason` 只写进时间线。
   - 上下限仍由 `pdmode` 决定，不加“禁止缩到 0”之类的请求级开关。
   - 按数量扩容只用于自动放置、且单个实例不跨节点的部署；其余返回错误码，扩容改用 `PUT /pd` 指定节点。缩容不受此限。
2. **由 server 选择缩掉的实例**：未填充槽位、没跑起来的、休眠的、在途最少的（含网关未取 KV 交接）、最新的，依次优先。目标不小于 1 时，唯一就绪的实例因此不会先于未就绪的被缩掉。满卡切换需要借用本次释放的卡且调用方未用 `remove` 指定全部实例时，若按默认顺序选出的实例分散在不同节点或落在外部租借节点上而无法放进新单元（如 D 的 TP 大于 P），server 在满足资格的节点上挑选代价最低且可放置的缩容组合。选中的在用实例在写放置的同一事务里标记 `draining`。
3. **排水开始时间与截止时间是实例上的两个可空时间列（`drain_started_at`、`drain_deadline`）。** 默认 300 秒，允许 0–3600 秒；现有 3 秒的最短排水保留（即 `0` 也在 3 秒路由重建宽限后切断）。它不能从别的数据推出（来自请求），又必须在重启和换主后有效并准确记录等待时长，所以落库。控制面换主后的 60 秒观察窗内，未到截止时间继续保守等待，但已到截止时间必须按时切断（超时事件标注在途未知而非误报 0）。结束时写事件（`INSTANCE_DRAIN_COMPLETED` 或 `INSTANCE_DRAIN_TIMED_OUT`），带结果、等待时长和到时时的在途数。
4. **满卡切换时，为新实例保留本次释放的卡。** 先找空闲卡；没有时，才把本次缩掉的实例所占的卡计入可用。

   ```mermaid
   flowchart TD
       subgraph OLD["1 退出的 P 还占着卡，同时已为 D 登记保留"]
           P1["P 排水：不接新请求"] --> P2{"在途请求和<br/>待取 KV 清空？"}
           P2 -->|"否，未到截止时间"| P2W["继续等待"]
           P2W --> P2
           P2 -->|"是"| P3["停止容器"]
           P2 -->|"否，已到截止时间"| P2T["切断剩余请求<br/>事件记下个数"]
           P2T --> P3
       end
       subgraph HOLD["2 卡已空出，只有新 D 能用"]
           H1["要腾卡的 P 全部停止<br/>开始计 10 分钟"] --> H2{"D 能启动？"}
           H2 -->|"暂时不能"| H3["重试"]
           H3 --> H2
       end
       subgraph NEW["3 卡由新 D 占用"]
           D1["同一事务<br/>写入 D，取走它用的卡的保留"] --> D2["加载模型、健康检查"]
           D2 --> D3["D 开始接请求"]
       end
       P3 --> H1
       H2 -->|"能"| D1
       H3 -->|"到时、重试耗尽、D 换了节点或被移除、部署停止"| Z["释放保留，写事件"]
       classDef ask fill:#fff4d6,stroke:#c98a00,color:#3d2b00
       classDef act fill:#dcebff,stroke:#2f6fd0,color:#0b2545
       classDef good fill:#dcf5e3,stroke:#2e8b57,color:#0f3d24
       classDef stop fill:#fde2e1,stroke:#c0392b,color:#4a1512
       class P2,H2 ask
       class P1,P2W,P3,H1,H3,D1,D2 act
       class D3 good
       class P2T,Z stop
   ```

   - 保留按卡登记在一张小表 `pd_gpu_reservations` 里（归属：`tenant, from Deployment.`），每张卡一行：部署、角色、节点、卡号（`node_id, gpu_index` 唯一）、到期时间与首次腾空时间 `freed_at`；与新放置在同一事务里写入。它不能推出：旧实例删除后、新实例写入前，没有别的数据说明这张卡已有去处。
   - 旧实例照常停止和删除，不改现有清理流程。整卡账本（推理调度、休眠唤醒与算力容器 `card_claims`）对其他部署与角色把保留的卡算作已占用，对该部署的这个角色算作可用；有保留的单元不会被 `autoPlaceUnit` 自动换到别的节点。
   - 新实例写入时，在 `CreateInstancesWithWarnings` 的同一事务里拒绝其他部署/角色占用保留卡，并删除本部署本角色所用卡的保留行。因此几个旧实例腾给一个新实例，或一个腾给几个，都没有空隙。
   - 到期时间先按本次最晚的排水截止时间加 10 分钟写入（`freed_at = NULL`）；同一 `(deployment_id, role, node_id)` 上所有腾卡的旧实例全部停止后，原子写入 `freed_at = now` 并将到期时间收紧为 `min(expires_at, now + 10m)`（只触发一次，跨重启安全）。到期、该节点上不再有这个角色的待启动单元（被移除、节点故障转移或排空迁走）、部署停止或删除时释放，并写事件；目标单元启动重试耗尽（`retry_exhausted`）时默认立即释放（可通过部署策略 `pd_reservation_release_on_retry_exhausted` 配置关闭以继续保留至到期）。
   - 只用于被旧实例独占的整卡。卡由外部平台租借的节点（`RequiresStopConfirmation == true`）不适用：旧实例停止时租借已归还，本地的保留管不到，返回 409。
   - 这是先停后起，容量在排水加模型加载期间下降。有空闲卡时不走这条路径。
5. **`pd.roles[]` 增加 `draining` 与最近的截止时间（`nearest_drain_deadline`）。** `draining` 含正在停止容器的实例。收敛条件是每个角色 `ready == desired` 且 `draining == 0`；`retry_exhausted` 表示不会自行收敛。
6. **监控给出按角色的事实，不给结论。** `GET /monitor/deployments/{id}` 支持 `?window=60s|5m`（默认 `5m`），在 `pd` 下增加 `roles[]`：`running`、`waiting`、`queue_p95_ms`、`ttft_p95_ms`、`prefill_p95_ms`、`kv_usage`（0–1 比例）、`tpot_p95_ms`、`as_of` 和 `reporting_instances`。其中 `ttft_p95_ms` 来自各角色引擎自身的 TTFT 指标，同时覆盖 vLLM 与 SGLang 的 60 秒与 5 分钟窗口；`prefill_p95_ms` 来自引擎 prefill 指标（SGLang 未导出时为 `null`）。没有数据为 `null`，不用 0 代替。
7. **所有放置写入都以读到的放置为条件。** 定时计划、节点失联重调度、自动重新挑选与多机/编辑写入，除调度代次外也要比较放置原文；不一致时重新读取再判断。这是上面各条的前提。

## 不采用的方案

- **在 server 内按负载扩缩**：与 ADR 0058 冲突，阈值随模型、硬件和负载变化。
- **原地把 P 改成 D**：角色是引擎的启动参数，必须重启进程。
- **只在写入时校验、不保留卡**：排水可长达 1 小时，其间其他部署或算力容器可以占走这些卡，结果是少了一个 P、D 也起不来。
- **把保留放在内存里**：重启后丢失，正好落在卡已释放、D 未启动的时段时无法恢复。
- **单独的操作对象与查询接口**：进度可由各角色的期望、就绪和排水数推出，不新增持久化对象。
- **扩容时收回仍在排水的实例**：能省一次加载，但要区分排水的起因（缩容、重启、驱逐），留待有实际数据后再议。

## 后果

- 新增两处持久化：实例行上的排水开始与截止时间列，和按卡登记的保留表 `pd_gpu_reservations`（含到期与腾空时间）。保留表平时为空。
- 外部控制器只需轮询和一个写接口。首版不提供推理指标的 Prometheus 抓取端点。
- 卡空出后最多闲置 10 分钟（启动重试耗尽时默认提前释放，可配置）。
- P、D 的 TP 不同时，一换一未必放得下，放不下时返回 409。
- 经 RDMA 从在线实例取权重不在本决策内。
