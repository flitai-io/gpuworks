# ADR 0132: 模型目录登记由 server 按 agent 报告的事实判定，force 按拒绝清单放行，越过的发现只记日志，删除登记目录前重新检查，不保留 `model.register_path`

日期：2026-12-07 · 状态：提议中（GWKS-199）

## 背景

登记节点上已有的模型目录有三个入口：`POST /api/v1/models/local`、`POST /api/v1/models/{id}/register-path` 与共享存储的 `POST /api/v1/storages/{id}/import`。此前由 agent 的 `model.register_path` 一次完成检查与判定：识别出恰好一个完整模型入口、目录可读、没有未完成的下载时返回路径、大小与元数据，否则返回一段英文错误。server 对不支持它的老 agent 另有一条回退路径，经 `fs.read_file` 读 `config.json` 与 README。

GWKS-199 遇到识别规则误判的目录：Qwen-Image 这类 pipeline 的组件类在 GPUWorks 里没有校验契约，目录本身完好，却登记不了，运维也没有任何绕过方式。识别规则还会继续变化，每次误判都要等一个新版本才能登记。

同时，登记进来的目录在删除时被整目录删除（agent 的 `rpcModelEvict`，共享存储的 `storage.remove`），删除代码不区分目录是 GPUWorks 下载的还是运维登记的。

## 决策

1. **agent 只报告事实。** 新 RPC `model.inspect_dir` 返回 `modelmetadata.DirInspection`：路径、大小、识别报告与每条发现（`check`、`path`、`detail`）。目录内容有问题时它照样返回，只在目录不能检查时（不存在、不是目录、在指定的存储外）返回错误。
2. **server 判定。** 三个入口都经 `admitModelDir` 判定：不带 `force` 时只登记完整的目录（恰好一个完整的模型入口、目录非空、没有未完成的下载），否则返回 `MODEL_DIRECTORY_REJECTED`，参数 `findings` 列出全部发现，`forceable` 说明带 `force` 重试能否登记。控制台只在 `forceable` 为 true 时提供强制登记。
3. **force 按拒绝清单放行。** 带 `force` 时，只有 `forceRefuses` 列出的检查仍然拒绝：空目录（`empty_model_directory`）与未完成的下载（`unfinished_download`）。其余发现，包括这个版本还不认识的检查，都作为警告放行。一个检查只在满足下列条件之一时加入清单：运维不需要 GPUWorks 改动就能在目录里消除它（删掉残留的 `.part`），或者越过它登记永远没有意义（目录里没有字节）。
4. **越过的发现不落库。** 发现随登记响应返回（`registration_findings`），server 日志记一条 warn，写明节点、路径与越过的检查。越过了发现的登记不改写模型已有的元数据。目录本身完整时，带不带 `force` 结果相同。
5. **删除登记或导入的目录前重新检查。** 两个删除入口（`DELETE /api/v1/models/{id}/nodes/{uuid}`、`DELETE /api/v1/models/{id}/storages/{storage_id}`）对登记或导入来的、仍在磁盘上的目录先调 `model.inspect_dir`：仍是一个完整模型时照旧删除；不是时只删记录、保留文件，响应带 `files_kept: true`；目录已不在时只删记录（agent 以 `PATH_NOT_FOUND` 回答）；检查失败时返回 409，什么都不删。GPUWorks 自己写下的目录（下载、复制、缓存）不检查。共享存储上的检查与删除经同一个能检查的在线写节点；不支持 `model.inspect_dir` 的老 agent 判断不了目录归谁，所以节点或共享存储的写节点都是老 agent 时返回 409 `AGENT_UPGRADE_REQUIRED`，什么都不删：共享存储的导入与删除可能经不同节点，agent 也可能被回滚，「老 agent 不可能接受过强制登记」并不成立。
6. **不保留 `model.register_path`。** 新 server 遇到老 agent 时以 `AGENT_UPGRADE_REQUIRED` 要求升级，不再回退到读文件。新 agent 不再响应 `model.register_path`。
7. **先核对目录归属。** 同一节点的本地目录或同一共享存储的目录不能与其他模型记录重合或互为父子，也不能占用 `.gpuworks`。下载、复制、缓存和登记都遵守此规则。即使带 `force`，新登记也只能越过识别发现，不能越过归属冲突。删除时先检查部署引用。已有登记或导入与其他记录重叠或占用了保留目录时，跳过目录检查和删除 RPC，只撤销这一条登记并返回 `files_kept: true`。平台管理的副本有冲突时返回 409 并保留记录和目录。先撤销重叠登记，确认有效目录后再重试。若冲突双方都是平台副本，需先备份并核实路径，移除失效的模型记录后重试。单纯撤回缓存任务不删除目录。

## 取舍

- **拒绝清单，而不是放行清单**：force 是给识别规则出错时用的。放行清单要为每一种新的误判改一次代码、发一个版本，正好失去了绕过的意义。代价是真正缺文件的目录（例如索引里列了却缺的分片）也能强制登记，缺的东西作为警告列出，部署时由引擎报错。
- **判定放在 server**：识别规则变化频繁，规则在 server 上只需升级一处；agent 报告的事实（有哪些文件、识别出什么）比规则稳定。代价是多一个 RPC，以及登记要求 agent 升级。
- **发现不落库**：按「新增持久化事实必须谨慎」，越过的发现只在响应与日志里。需要在模型详情里长期显示时另行决定。
- **目录归属的边界。** 独占目录沿用决策 5。未登记的子目录无法靠归属检查识别。对模型根目录的检查与删除分两次 RPC 执行，中间新增的文件仍有被删除的风险。路径按节点的存储根目录规范化，不解析符号链接或挂载别名。
- **不按 [ADR 0122](0122-compat-code-support-window.md) 保留 `model.register_path`**：只有比 agent 老的 server 才会调用它。[升级与版本兼容](../how-to/upgrade-and-compatibility.md#版本不一致时会怎样)对「老 server + 新 agent」要求先升级 server，计算节点页把高于 server 的 agent 标为「待对齐」，控制台的 agent 升级以 server 的版本为目标。保留它就要在 agent 里留着旧的单入口判定，等于登记规则在 agent 里还有一份副本，正是决策 1、2 要去掉的。ADR 0122 仍是提议中，它的登记文件与检查还没有实施。代价是 server 回滚期间，老 server 对新 agent 的登记以「未知方法」失败，直到 agent 对齐。

## 验证

- `TestAdmissionByMode`：同一组目录在两种模式下的判定，含这个版本不认识的检查；`forceable` 与带 `force` 的判定一致。
- `TestForceRefusesWhatItsListNames`：往 `forceRefuses` 加一项就足以让带 `force` 的登记拒绝它。
- `TestEntryPointsAdmitThroughTheDirectoryCheck`：三个入口都只检查一次、按同一判定登记或拒绝，拒绝时不写记录。
- `TestForcedRegistrationKeepsExistingMetadata`：越过发现的登记不改写已有元数据。
- `TestInspectingWithAnOlderAgentAsksForAnUpgrade`：老 agent 返回 `AGENT_UPGRADE_REQUIRED`。
- 删除：登记或导入的目录检查结果不完整时不调删除 RPC、记录删除且 `files_kept` 为 true；完整时照旧删除；下载来的目录不检查；老 agent 照旧删除；检查失败时 409 且不删记录。
- `TestForceRegistrationThroughRealAgent`（真实 agent）：强制登记与拒绝；强制登记一个装着两个模型的上级目录后删除，目录与其中文件都还在。
- `TestDeletingOverlappingModelDirectoriesDoesNotCallAgent` 和 `TestModelDirectoryCacheRemovalAndUpsert` 覆盖登记撤销、平台副本冲突以及缓存删除与重试。
