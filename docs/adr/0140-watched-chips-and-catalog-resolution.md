# ADR 0140：推理模板关注芯片的目录解析、服务端校验与未知 CC 匹配语义

日期：2026-12-10 · 状态：已接受，已实施

## 背景

推理模板页允许用户选择当前环境尚未接入的芯片型号来浏览可用模板，此前入口名为「编辑芯片」，仅能从固定静态列表勾选。实际使用中有三个问题：

1. **主流与国产衍生卡覆盖不足，且静态列表永远追不上新卡**：如 NVIDIA H20 / L20 / H800 / A800 / RTX 6000D、AMD MI325X / MI350X / MI355X、海光 K100_AI / BW100 / BW105 / Z100、PPU M890P 等未收录；当新卡出现时，用户需要能够输入自定义关注芯片，并看到该芯片在当前目录中的真实匹配数量。
2. **模板筛选与真实部署共用同一套 `chipmatch` 谓词**：built-in 种子模板的 `gpus` 谓词决定真实部署时的选档与调度（ADR 0009 决策 10–11）。如果为了方便用户输短名（如 `M890`、`P800`、`910C3`）而放宽内置 `gpus.name` 正则，会直接改变生产调度匹配范围，引入未经硬件验证的误匹配。
3. **跨层契约分散风险**：如果没有统一的跨端芯片键、厂商事实归口和服务端校验入口，前端与后端容易重复维护厂商正则、CC/架构 ID 格式规则、命名规范化与错误码，且未知算力（`cc <= 0` / `NaN` / `Inf`）的 NVIDIA 卡在 `chipmatch` 中会被 `<x` 谓词误判命中或触发误拒。

## 决策

1. **内置种子谓词保持不动，短名与别名在静态目录层解析（延续 ADR 0009 决策 10–11）。**
   - 不为关注芯片或自定义输入放宽 `internal/server/inferencecatalog/seed/catalog/models/**` 中任何内置 spec 的 `gpus` 谓词；部署与调度仍严格按已验证的内置谓词匹配。
   - 用户输入短名或常见别名（如 `M890`、`M890P`、`P800`、`Ascend910B`、`910C3`、`H20`、`6000D`）时，由 `hardwarecatalog.LookupByNameOrAlias` 归一化到静态目录的标准条目（例如 `PPU M890`、`Kunlunxin P800 PCIe`、`NVIDIA RTX 6000D`），再参与模板筛选。
   - 静态目录（`internal/server/hardwarecatalog/catalog.go`）只服务于假设性模板筛选，不构成运行时支持声明，也不参与调度；新增条目需在代码注释中标明来源（如 NVIDIA CUDA GPUs 算力表、`seed/gpu_names_test.go` 实机探针名、`seed/ppu_m890p_test.go`、ADR 0009 决策 10、内置 AMD CDNA 3/4 种子 spec）。

2. **厂商身份、型号提示与额外匹配维度单一归口于 `internal/accelerator`。**
   - 每个厂商是否需要型号之外的匹配事实（NVIDIA 为 `"cc"`，AMD 为 `"arch_id"`，其余按名称匹配的厂商为空）以及未带品牌前缀时的型号提示正则（`modelNameHint`），一律声明在 `internal/accelerator/<vendor>.go` 的 `vendorSpec` 上，通过 `accelerator.TemplateMatchField(vendor)` 与 `accelerator.SuggestVendorByModelName(name)` 暴露。
   - `internal/server/hardwarecatalog` 不维护第二套厂商正则或 `switch vendor` 分支，只调用 `internal/accelerator` 生成 `VendorProfiles`、计算 `ChipKey` 与提供厂商提示。与 `accelerator.InferVendor` 不同，`SuggestVendorByModelName` 遇到无法识别的型号名返回空字符串，绝不默认猜成 NVIDIA。

3. **规范 `ChipKey` 契约、版本升级与旧键迁移退场条件。**
   - 静态目录、环境实测 GPU 与自定义关注芯片共享同一 URL 安全的规范键格式：`v1~<vendor>~<base64url(lower(NormalizeGPUName(name)))>~<cc>~<arch_id>`。分隔符使用 RFC 3986 非保留字符 `~`，避免 `URLSearchParams` 转义，也避免型号名中的空格或标点产生歧义；`cc` 经 `hardwarecatalog.FormatCC` 归一化（如 `9.0` → `9`），`arch_id` 小写。
   - 该键持久化在浏览器的 `localStorage` 与 `?chip=` 查询参数中。未来若键结构变更，新增 `v2~...` 版本并保留 `v1~` 读取迁移。
   - 前端 `ui/src/pages/inferenceTemplateFlat.ts` 中的 `legacyChipTuple`、`keyMigrations`（以及 `chipDisplayLabel` 在缺少服务端 `display_name` 时的前缀裁剪兜底）仅用于把历史无 `v1~` 前缀的 NUL 分隔 `localStorage` 数据与 `?chip=` 链接无感迁移到 `v1~` 键。**退场条件**：经历一个完整正式发版周期且不再存在未迁移的旧键持久化数据后，可移除该兼容层。

4. **`GET /api/v1/inference-templates/chips/resolve` 限于只读规划校验，服务端拥有校验规则与 ADR 0067 错误码。**
   - 该接口只做只读规范化、目录/别名命中、跨品牌纠偏（`vendor_conflict`）、环境已接入去重（`detected_duplicate`）、字段校验与全目录 `chipmatch` 匹配数预览，不写入数据库，也不在服务端持久化用户关注芯片列表（关注芯片维持浏览器本地偏好）。
   - 所有业务校验规则（型号长度 `<= 80`、受支持厂商、NVIDIA `0 < cc <= 30`、AMD `arch_id` 语法）全部由服务端拥有；前端表单（`CustomChipForm.tsx`）的 Zod schema 仅检查必填项是否存在（其中额外字段是否必填读取服务端下发的 `vendor_profiles[].extra_required`），不复制格式、长度或数值区间正则。网络异常导致无法完成服务端校验时，前端阻断提交并提示重试，不离线保存未经校验的原始值。
   - `field_errors` 返回的全部错误码（`NAME_REQUIRED`、`NAME_TOO_LONG`、`VENDOR_REQUIRED`、`VENDOR_INVALID`、`CC_REQUIRED`、`CC_INVALID`、`ARCH_ID_REQUIRED`、`ARCH_ID_INVALID`）在 `internal/server/messages/catalog_template.go` 声明为 `ChipFieldError*` 常量，由 `scripts/i18n-check.mjs` 自动校验中英文文案齐全（ADR 0067）。

5. **`chipmatch` 中未知算力（`cc <= 0` / `NaN` / `Inf`）的匹配语义。**
   - 当 NVIDIA GPU 的算力未知（`cc <= 0`、`NaN` 或 `Inf`）时，`chipmatch.Evaluate` 对所有声明了 `gpus.cc` 的谓词（`>=x`、`<x`、`x`、`x..y`）一律判定不匹配（原因 `"compute capability unknown"`）。
   - 因此未知算力的卡既不会命中带 `cc` 上下界的 spec，也不会被带 `cc` 条件的 `unsupported` 规则误拦截（例如避免 `0.0` 误中 `<8.0` 谓词或 `<9.0` 拒绝规则），与 ADR 0019「缺失硬件事实不静默满足边界条件」保持一致。该行为同时作用于模板预览与部署选档。

## 不采用的方案

- **放宽内置模板的 `gpus.name` 正则以直接命中短名和衍生卡**：会连带改变真实部署与调度选档，违反 ADR 0009 决策 10–11，在无实机验证证据的情况下引入误调度风险。
- **把厂商型号提示与 `extra_field` 规则留在 `hardwarecatalog`**：会在 `internal/accelerator` 之外制造第二份厂商身份表，后续新增厂商时容易漏改（违反 `docs/dev/add-accelerator-vendor.md`）。
- **前端离线通过 Zod 校验并允许网络失败时直接保存自定义芯片**：会在 TS 与 Go 之间复制格式和范围规则，且断网时可能将非法 CC/`arch_id` 写入 `localStorage`。
- **在服务端数据库持久化关注芯片列表**：关注芯片是按浏览器/视角切换的浏览筛选器，不构成集群状态，无需引入新的数据库迁移与多端同步复杂度。

## 后果

- 新增厂商时只需在 `internal/accelerator/<vendor>.go` 填写 `modelNameHint` 与 `templateMatchField`（可选），`hardwarecatalog.VendorProfiles`、`SuggestVendorHint` 与 `/chips/resolve` 自动生效，无需再改多处 `switch`。
- `internal/server/api/inference_template_chips.go` 的 `summarizeFilteredInferenceModels` 在单次遍历内同时计算筛选计数、`operation_counts` 与 `available_engines`，并使用请求级本地缓存解析 `APIContract`，避免无界全局 `sync.Map` 与三倍目录扫描。
- 当 `ListDistinctDetectedGPUs()` 查询失败时，`/chips/resolve` 返回 HTTP 500 而非吞错跳过重复检测。
- 未知 CC 的 NVIDIA 卡在部署选档与模板筛选中行为统一：不命中也不触发任何带 `gpus.cc` 条件的规则。
