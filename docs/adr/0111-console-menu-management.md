# ADR 0111: 控制台菜单由 server 解析：内置目录加管理员的覆盖，按稳定 id 存成带类型的行，角色只能收窄

日期：2026-12-02 · 状态：已接受，已实施（扩展等级的说法见 [ADR 0084](0084-extension-levels-and-table-kind-registry.md)；与 [ADR 0071](0071-installable-extensions.md) 的控制台清单 `nav` 并存；表归平台数据，见 [ADR 0094](0094-tenant-as-ownership-scope.md) 决策 9）

## 背景

控制台的左侧菜单写死在 `ui/src/navigation.tsx`：六个分组、十九个条目，顺序、图标、路径都在前端。管理员要让用户常用的页面排在前面、隐藏用不到的入口、加上内部 wiki 之类的外部链接，只能改代码。产品要的是平台自己的菜单管理，而且以后别的功能（例如安装在平台上的应用）也要能放一个条目进菜单，让管理员决定放在哪里。

决定形状的事实：

- 前端不做业务判断（`CLAUDE.md`）：哪些条目对谁可见、排在哪里、叫什么，应由 server 算好下发，前端只渲染。
- 控制台已经有一个由 server 决定、每个页面都会读一次的入口：`GET /api/v1/console/manifest`（功能可用性、扩展的 `nav`、横幅），控制台各处共享这一次读取（`extensions/featureAccess.ts`）。
- 编译进 server 的扩展经 `NavContributor` 交出菜单条目（`dto.NavContribution`），但社区控制台从未渲染清单里的 `nav`；控制台扩展（`ui/src/extensions/<id>`）在前端自己合并条目。
- 角色今天只有 `admin` 与 `user`（`store.User.Role`）；租户已经存在（ADR 0094 第 1 步），但会话还不带租户，也没有租户管理员。
- 核心还没有审计表（[ADR 0104](0104-audit-events.md) 尚未实施），现有的审计是带 `"audit", true` 的日志行。

## 决策

1. **菜单的定义只在 server。** `internal/server/menu`（叶子包，不依赖 store 与 HTTP）定义内置分组与条目的唯一一份：稳定 id、默认分组、路径、`also`、图标名、默认名称的 i18n 键、允许的角色、所属功能。前端的 `navigation.tsx` 只剩渲染模型与按路径匹配；图标按名字在 `app/menu/menuIcons.ts` 里画，Go 测试 `TestConsoleDrawsEveryMenuIcon` 保证两边的图标集一致。
2. **稳定 id。** 内置分组沿用控制台扩展已在用的 id（`overview`、`observability`、`compute`、`models`、`inference`、`admin`）；内置条目为 lower_snake（`dashboard`、`nodes`、`api_keys`、`settings`……），`TestEveryBuiltinEntryHasAStableID` 钉住列表，改名等于迁移；扩展条目为 `ext:<扩展名>:<条目 id>`；自定义分组与条目为 `custom.` 加 4–32 个小写字母或数字，由编辑器生成。
3. **存覆盖，不存快照。** 管理员的定制是相对目录的覆盖，按稳定 id 存：`menu_states`（一行：`revision`、`landing_item`、`updated_by`、`updated_at`）、`menu_groups`（`entry_id`、`custom`、`position`、`hidden`、`label_en`、`label_zh`）、`menu_items`（另有 `group_id`、`roles_set`、`icon`、`target_kind`、`target_url`、`target_path`）、`menu_item_roles`（`entry_id`、`role`）。没有行的条目完全按目录。顺序的规则：一个列表（分组之间，或一个分组里的条目）只要不再是默认顺序，编辑器就给其中每个成员一个 `position`；解析时有位置的按位置排，没有位置的（后来版本新增的内置条目）按默认顺序插在它默认的前一个成员之后。所以新版本加的条目出现在它的默认位置，即使管理员重排过那个分组。
4. **目标的种类是带类型的列。** 自定义条目有 `target_kind`：`internal`（`target_path`，必须是控制台页面或已安装扩展条目的页面，server 按 `menu.ConsolePages` 校验，`TestConsolePagesMatchTheConsoleRoutes` 保证它与 `ui/src/App.tsx` 的路由一致）或 `external`（`target_url`，只接受绝对的 `http`/`https`，在新标签页以 `rel="noopener noreferrer"` 打开）。以后加一种目标（例如 `app`：平台上安装的应用），是加一个常量、一列 `target_app_id`、`validTarget` 里的一个分支与它的渲染，现有的行与线格式不变。没有 JSON 口袋。
5. **server 解析菜单，放进控制台清单。** `GET /api/v1/console/manifest` 新增 `menu`：调用者看到的有序分组与条目、`landing`（`/` 打开的路径）。解析是纯函数 `menu.Resolve`：目录（内置加扩展条目）套上覆盖，去掉隐藏的分组与条目、调用者角色看不到的条目、所属功能为 `hidden` 的条目，功能 `locked` 的条目标上 `locked`，空分组去掉。名字：内置与扩展条目带 `label_key`，管理员改过的名字为 `label: {en, zh}`；某个语言为空时用 `label_key` 的默认名（自定义条目用另一语言），这一步在控制台按语言渲染，因为内置名称的文本属于前端语言包（i18n-check 管着），server 不复制一份。侧边菜单、面包屑的分组名与 `/` 的跳转都读这一个 `menu`，没有第二个来源。
6. **角色只能收窄。** 每个条目有它允许的角色（内置条目今天对 `admin`、`user` 都允许；扩展条目可以只对管理员）。覆盖里的 `roles` 与允许的角色取交集；保存时含不允许的角色以 `MENU_ROLE_NOT_ALLOWED` 拒绝。隐藏总是可以，放宽永远不行。未知的账号角色按 `user` 看菜单。
7. **不会把自己锁在外面。** 菜单管理在「设置」的「菜单」标签里。保存时隐藏「设置」、把它从管理员可见范围拿掉或隐藏它所在的分组，以 `MENU_SETTINGS_REQUIRED` 拒绝；解析时管理员无论存了什么都能看到「设置」（库里被手工改坏时也一样）。首页：管理员选的条目对调用者可见时打开它，否则打开 `dashboard`，再否则打开调用者菜单里的第一个控制台页面。菜单只管导航，不是授权：隐藏的页面照样能按地址打开，页面与接口照常按角色校验。
8. **扩展的条目。** 编译模块经 `NavContributor` 交出的条目以 `ext:<扩展>:<id>` 进入目录，管理员可以像内置条目一样移动、隐藏、改名、收窄；它指定的分组菜单里没有时归入 `admin`，图标不在图标集里时画成 `document`。扩展卸载后条目从目录消失，它的覆盖保留但不生效（休眠）；保存不动休眠的行，重新安装后条目回到管理员放的位置；重置时一并删除。插件包清单里的 `ui.nav`（`extapi.NavDecl`）将来接进同一个 `Contribution`，不用改模型。控制台扩展自己在前端声明的条目不经 server，仍在前端并入解析好的菜单末尾；与 server 菜单里同一路径的条目以 server 的为准，所在分组被管理员隐藏时随之不显示。要让这类条目可以被管理，扩展在 server 侧用 `NavContributor` 声明它。
9. **编辑接口。** `GET /api/v1/console/menu` 返回可编辑模型（当前布局含隐藏项、默认布局、角色、图标集、上限）；`PUT` 整体替换定制，请求只列与默认不同的部分，在一个事务里检查版本、替换行、版本加一，版本不对以 409 `MENU_REVISION_CONFLICT` 拒绝；`POST /console/menu/preview` 按保存的规则校验并解析出每个角色的菜单，不保存；`POST /console/menu/reset` 删除全部定制。都只给管理员（`managementAdmin`）。每次保存与重置写一条 `"audit", true` 的日志行（操作者、动作、版本），表头记最后保存的人与时间；ADR 0104 的审计表实施时，这两条路由按它的规则在写入的同一事务里追加事件。
10. **每次请求的代价。** 清单每次被读，菜单按（版本、角色、目录里各功能的可用性）缓存在进程里（`menu.Cache`）：一次请求只做一次按主键读 `menu_states.revision`；版本变了才读四张小表、重新布局。集群里另一个成员保存后，本成员下一次读到新版本就失效重算。

## 扩展等级

- 菜单条目的来源：现在 L1（一处目录 `menu/builtin.go`，扩展经编译期的 `NavContributor` 登记），目标等级 L1。准则 3 逐条：1 已是 L1；2 管理员的定制是数据，但它是核心自己的设置，不是扩展契约，加条目的变化（新功能、新应用）来自发版或已安装的扩展；3 解析在清单请求路径上，只查缓存；4 不在容器或宿主上执行任何东西；5 不需要真机；6 没有扩展的 server 也用这个机制（定制内置菜单）；7 不新增对外契约：线格式只在核心 API 上。
- 插件包的 `ui.nav` 接入时仍是 L1 的同一个接缝（`Contribution`），不新开表种类：菜单条目是展示，管理员的放置是核心数据，没有需要按规则合并的扩展答案。
- 目标种类：L1，新增一种是改核心（决策 4）。

## 取舍

- **覆盖 vs 快照**：存一份完整菜单最简单，但新版本加的条目要么不出现，要么要写合并逻辑；覆盖只存差异，新条目自然出现在默认位置。代价是顺序规则要说清楚（决策 3），以及编辑器保存时要算出最小差异。
- **菜单放进清单 vs 新开一条路由**：清单本来就是控制台每次加载读一次、所有外壳部件共享的那一份，放进去不增加请求，也只有一个来源；另开路由要么多一次请求，要么两份状态。
- **内置名称在前端 vs server 下发 `{en, zh}`**：server 下发两种语言的文本会把前端语言包复制一份进 Go，i18n-check 管不到；下发 `label_key`，管理员的名字才是数据。
- **前端生成自定义 id vs server 分配**：整体替换的保存里，新分组和放进它的新条目要在同一个请求里互相引用；由编辑器按 server 的语法生成 id，server 校验语法与唯一性。
- **首次绘制**：控制台等清单回来再画菜单，不先画默认菜单再跳；同一浏览器再次打开时先画这个用户上次看到的菜单（`localStorage`），清单回来后替换。清单读失败且没有缓存时，菜单显示「加载失败」与重试。

## 刻意不做

- **按用户的个人菜单**：没有个人覆盖层。需要时是在 `menu_items` 之外加一层按用户的覆盖，解析时叠在平台覆盖之上，只能隐藏与重排。
- **按租户的菜单**：今天菜单是平台数据，所有租户共用。ADR 0094 的租户已有，但会话还不带租户、也没有租户管理员；那一步做完后，按租户的菜单是明显的下一步：四张表加 `tenant_id`（按 ADR 0094 决策 6），缓存键加租户，平台管理员的定制作为默认、租户管理员只能在其上收窄。届时编辑路由也要从「管理员」改成 ADR 0101 的动作。
- **还不存在的功能的条目**：不为应用等尚未上线的功能预留条目或目标种类，只留了扩展点（决策 4、8）。
- **把菜单当权限**：隐藏条目不拦截页面或接口。

## 实施状态

已实施：`internal/server/menu`（目录、覆盖、布局、解析、校验、缓存）、迁移 259 与 `store/menu.go`、服务 `internal/server/consolemenu`（经 `api.Deps.Menus` 交给 api；为此把日志的三个回调并成 `api.LogsHooks`，`api_deps_fields` 从 64 收紧到 63）、`api/console_menu.go` 与清单的 `menu`、控制台的侧边菜单与「设置 → 菜单」编辑器。插件包 `ui.nav` 的接入随插件包控制台包的实施再做。
