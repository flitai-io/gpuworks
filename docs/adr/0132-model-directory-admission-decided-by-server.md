# ADR 0132: 模型目录登记由 server 按 agent 报告的事实判定，force 按拒绝清单放行，越过的发现只记日志，删除登记目录前重新检查，不保留 `model.register_path`

日期：2026-12-07 · 状态：提议中（GWKS-199） · 2026-12-25 修订登记与删除边界 · 2026-12-27 补充格式识别原则

## 背景

登记节点上已有的模型目录有三个入口：`POST /api/v1/models/local`、`POST /api/v1/models/{id}/register-path` 与共享存储的 `POST /api/v1/storages/{id}/import`。此前由 agent 的 `model.register_path` 一次完成检查与判定：识别出恰好一个完整模型入口、目录可读、没有未完成的下载时返回路径、大小与元数据，否则返回一段英文错误。server 对不支持它的老 agent 另有一条回退路径，经 `fs.read_file` 读 `config.json` 与 README。

GWKS-199 遇到识别规则误判的目录：Qwen-Image 这类 pipeline 的组件类在 GPUWorks 里没有校验契约，目录本身完好，却登记不了，运维也没有任何绕过方式。识别规则还会继续变化，每次误判都要等一个新版本才能登记。

同时，登记进来的目录在删除时被整目录删除（agent 的 `rpcModelEvict`，共享存储的 `storage.remove`），删除代码不区分目录是 GPUWorks 下载的还是运维登记的。

## 决策

1. **agent 只报告事实。** 新 RPC `model.inspect_dir` 返回 `modelmetadata.DirInspection`：路径、大小、识别报告与每条发现（`check`、`path`、`detail`）。目录内容有问题时它照样返回，只在目录不能检查时（不存在、不是目录、在指定的存储外）返回错误。
2. **server 判定。** 三个入口通过 `admitModelDir` 使用下表的规则。普通登记被拒时，`MODEL_DIRECTORY_REJECTED` 的 `findings` 列出检查结果。控制台仅在 `forceable` 为 true 时提供强制登记。
3. **force 按拒绝清单放行。** 带 `force` 时，只有 `forceRefuses` 列出的检查仍然拒绝：空目录（`empty_model_directory`）、未完成的下载（`unfinished_download`）和已知属于另一模型的组件（`model_component`）。其余发现，包括这个版本还不认识的检查，都作为警告放行。一个检查只在满足下列条件之一时加入清单：运维不需要 GPUWorks 改动就能在目录里消除它（删掉残留的 `.part`），或者越过它登记永远没有意义（目录里没有字节），或者该目录已由另一个模型拥有。
4. **越过的发现不落库。** 发现随登记响应返回（`registration_findings`），server 日志记一条 warn，写明节点、路径与越过的检查。越过了发现的登记不改写模型已有的元数据。目录本身完整时，带不带 `force` 结果相同。已核实声明文件且仅有 `unknown_task` 提示时也按普通登记刷新元数据。
5. **删除登记或导入的目录前重新检查。** 两个删除入口（`DELETE /api/v1/models/{id}/nodes/{uuid}`、`DELETE /api/v1/models/{id}/storages/{storage_id}`）对登记或导入来的、仍在磁盘上的目录先调 `model.inspect_dir`：仍是一个完整模型时照旧删除；不是时只删记录、保留文件，响应带 `files_kept: true`；目录已不在时只删记录（agent 以 `PATH_NOT_FOUND` 回答）；检查失败时返回 409，什么都不删。GPUWorks 自己写下的目录（下载、复制、缓存）不检查。本地检查保留所选存储根下的父模型上下文。共享存储上的检查与删除经同一个能检查的在线写节点；不支持 `model.inspect_dir` 的老 agent 判断不了目录归谁，所以节点或共享存储的写节点都是老 agent 时返回 409 `AGENT_UPGRADE_REQUIRED`，什么都不删：共享存储的导入与删除可能经不同节点，agent 也可能被回滚，「老 agent 不可能接受过强制登记」并不成立。
6. **升级提示。** 不支持 `model.inspect_dir` 的节点返回 `AGENT_UPGRADE_REQUIRED`，不会回退到 `model.register_path` 或逐个读取文件。支持声明检查的 agent 在有检查发现时标记 `checks_component_declarations`，即使清单解析失败也会标记。缺少这一能力时，若旧 agent 仅报告组件未验证、推测文件缺失，或因管线清单读取失败而未识别出入口，server 在可强制的普通拒绝中追加升级建议（`agent_upgrade_recommended`）。保留原始错误与强制入口。该标记本身不证明文件齐全。

### 宽松识别，谨慎拦截，允许人工兜底

登记记录模型的位置。推理引擎在加载时判断能否运行。普通登记与存储扫描共用文件判断。下表适用于路径合法、可读、范围检查已通过的目录。多项同时命中时，以限制最严格的一项为准。

| 检查结果 | 登记处理 |
|---|---|
| 识别到一个独立模型入口，声明的文件齐全 | 普通登记 |
| 不认识 Python 组件类名 | 继续核对组件目录和权重索引，类名本身不阻止登记 |
| 出现新的文件组织方式 | 能识别入口且声明的依赖齐全即可普通登记 |
| 仅缺少 GPUWorks 根据类名推测的文件 | 允许普通登记 |
| 清单列出的组件目录缺失或为空，或缺少索引列出的分片 | 指出缺失路径，允许强制登记 |
| 未识别出入口或同时识别出多个入口 | 提示检查所选目录，允许强制登记 |
| 空目录、未完成下载、仅属于另一模型的组件 | 始终拒绝 |

无状态组件（例如 Sentence Transformers 的 `Normalize`）无需保存文件。原生 Wan2.2 的专家目录只有配置时，扫描标记为不完整，仍可强制登记。专家数据可使用其他文件名或放在子目录中。

例如，Qwen-Image 的编码器类名可能尚无对应规则。即使如此，agent 仍须读取该组件的权重索引。旁边存在另一份权重也不能替代索引指定的分片。数值数组等管线配置不会成为组件。清单显式指定的本地 `subfolder` 同时决定组件归属和检查位置。当 `pretrained_model_name_or_path` 与当前目录的组织名和模型名或 Hub 缓存仓库标识一致时，仍检查本地子目录。其他仓库的依赖不能由同名本地目录满足。不同导出并存时，组件所属库的标准索引优先，其次是该库的变体索引。该库已有散放的权重时，其他库的索引不会覆盖它。优化器和适配器索引不作为组件权重索引。

**删除保持原有门槛。** 对只能确认声明文件齐全的模型，agent 仍报告 `incomplete`，并用 `declared_files_present` 表示已核对声明。缺少这一信息时不推断已检查。登记可以接受这类模型，删除时仍按 `Complete()` 重新检查。不能严格确认完整性时只删登记，保留目录及文件。

### 新增权重格式时的两条原则

1. **公共解析流程不包含具体权重格式的业务判断。** 每种格式通过 `Rule` 注册。规则报告入口、组件归属、文件和检查发现。公共流程合并入口、排除非独立组件，再读取元数据并推断任务。新增格式时，格式专用的判断留在规则内。
2. **格式规则依据格式契约和实际文件，不依赖某个模型的发布习惯。** 仓库名、固定分片数、样本中的文件名和目录名都不能单独决定识别结果。文件头或索引能确认缺片时，报告缺失的分片。证据不足时保留未知状态和已有的人工兜底。

例如，DSW 规则在当前目录或其直接子目录内读取文件头，用模型、来源、分片编号和总数识别一组权重。从直接子目录拼组时，至少需要两个有效分片，其模型、来源和分片总数相同，编号不同。单个残缺分片保留在自己的目录中，可强制登记。文件名规律可用于提示缺片位置，不能单独证明目录归属。识别整组权重不代表已验证引擎的全部辅助文件，也不改变 [ADR 0076](0076-rank-scoped-weights.md) 规定的按 rank 部署方式。

根目录没有 `config.json` 且只剩一个模型入口时，公共流程才读取该入口提供的可选相对路径 `FallbackConfig`。DSW 规则仅在分片目录中找到唯一配置时提供它。没有配置仍可登记，缺少任务证据时不猜测模型能力。

## 取舍

- **拒绝清单，而不是放行清单**：force 是给识别规则出错时用的。放行清单要为每一种新的误判改一次代码、发一个版本，正好失去了绕过的意义。代价是真正缺文件的目录（例如索引里列了却缺的分片）也能强制登记，缺的东西作为警告列出，部署时由引擎报错。
- **登记成本与风险。** 登记成功后，引擎仍可能在加载时发现缺少未列明的词表或不支持该布局。接受这个代价，避免每个新组件都要等 GPUWorks 发版。server 统一执行登记策略。需要获取新的文件证据时也要升级 agent。
- **发现不落库**：按「新增持久化事实必须谨慎」，越过的发现只在响应与日志里。需要在模型详情里长期显示时另行决定。
- **删除前重新检查，而不是所有登记目录都只删记录**：普通登记的完整模型删除行为不变。代价是删除登记目录时多一次 RPC，强制登记的上级目录 GPUWorks 不会再删，要运维自己清理。边界：上级目录的根下直接放着一个模型的文件、子目录里还有别的模型时，检查结果是完整，删除时照旧删整个目录；这种目录不带 `force` 也能登记，是存量情形，目录之间的归属与重叠另行处理。只在子目录里放模型的上级目录（一个或多个）、HF cache 根目录都检查为不完整，删除时保留文件。检查与删除是两次 RPC，其间新放进目录的内容随目录一起删除。另一个代价：节点仍是老 agent 时，登记或导入来的目录要先升级 agent 才能删除文件。
- **不按 [ADR 0122](0122-compat-code-support-window.md) 保留 `model.register_path`**：只有比 agent 老的 server 才会调用它。[升级与版本兼容](../how-to/upgrade-and-compatibility.md#版本不一致时会怎样)对「老 server + 新 agent」要求先升级 server，计算节点页把高于 server 的 agent 标为「待对齐」，控制台的 agent 升级以 server 的版本为目标。保留它就要在 agent 里留着旧的单入口判定，等于登记规则在 agent 里还有一份副本，正是决策 1、2 要去掉的。旧 agent 的兼容处理按已接受的 ADR 0122 登记并检查支持窗口。代价是 server 回滚期间，老 server 对新 agent 的登记以「未知方法」失败，直到 agent 对齐。

## 验证

- `TestEntryFallbackConfig` 覆盖根配置优先、入口冲突、组件过滤、路径范围与诊断来源。
- `TestDSWScanAndOwnership`、`TestDSWGroupEvidence` 和 `TestDSWMissingRank` 覆盖权重改名、平铺与分目录存放、分片冲突、缺片和组件归属。
- `TestAdmissionByMode`：同一组目录在两种模式下的判定，含这个版本不认识的检查；`forceable` 与带 `force` 的判定一致。
- `TestForceRefusesWhatItsListNames`：往 `forceRefuses` 加一项就足以让带 `force` 的登记拒绝它。
- `TestEntryPointsAdmitThroughTheDirectoryCheck`：三个入口都只检查一次、按同一判定登记或拒绝，拒绝时不写记录。
- `TestForcedRegistrationKeepsExistingMetadata`：越过发现的登记不改写已有元数据。
- `TestInspectingWithAnOlderAgentAsksForAnUpgrade` 覆盖不支持检查 RPC 的节点。`TestAdmissionOldPipelineReport` 与 `TestInspectDirDeclarationWire` 核对旧响应、升级建议、强制登记和字段缺省值。
- `TestManifestRegistrationAndRemoval`、`TestScanManifestDeclarations` 和 `TestDirectoryRemovalRechecksOperatorFilesBeforeDeleting` 覆盖普通登记、扫描、缺片诊断和删除保护。检查失败时保留登记和文件。
- `TestForceRegistrationThroughRealAgent`（真实 agent）：强制登记与拒绝；强制登记一个装着两个模型的上级目录后删除，目录与其中文件都还在。
