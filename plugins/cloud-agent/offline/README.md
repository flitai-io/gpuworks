# GPUWorks 云端 Hermes 完整离线包

本包包含可动态加载的云端 Agent 插件、CubeSandbox 0.7.3、Hermes
0.22.6 沙箱镜像及 Python 依赖、官方 envd、便携 QEMU、Ubuntu 24.04
基础镜像、Cube 所需系统安装包及数据库/代理等基础服务镜像。无需执行在线
apt、pip 或镜像拉取。Hermes 的两个兼容补丁和摘要随包提供。

模型由现有 GPUWorks 提供，本包不重复携带模型权重和推理引擎。需要已有
支持 Hosted Agent 能力的 `gwx/1` GPUWorks 控制端，以及正在运行的本地模型。
无模型时可以完成运行环境安装，但不能开始 Agent 推理任务。

## 平台要求

- Linux x86_64、systemd/cgroup v2、Python 3.12 或更新版本、OpenSSH client，
  以及用于只读网络检查的 `ip`、`bridge`、`iptables-save`、`nft`。
  CPU 与宿主内核支持 KVM 和嵌套虚拟化，存在 `kvm` 组。
- 运行节点至少留出 12 GiB 内存、4 个逻辑 CPU、35 GiB 实际空闲磁盘；
  数据盘为 60 GiB 稀疏盘，后续用户文件另计。运行服务禁止交换。
- 运行节点与 GPUWorks 控制端同机；标准 Cube API 支持后续独立节点接入，
  本安装器不自动修改远程控制端的路由。
- 使用具有 sudo 权限的专用非 root 账户。只在新建的独立虚拟机中安装 Cube
  及其 Docker，不启动第二个宿主 dockerd，不改变宿主桥、路由或防火墙。

## 安装

发行归档的固定输入和构建指令见[离线发行配方](RELEASE.md)。

先核对发布方提供的整个 tar.gz SHA-256，再解压。包内 `bundle.json`
记录所有文件的字节数和 SHA-256，安装器在创建状态目录和运行环境前逐个核验，
然后调用 GPUWorks 校验内层包的发布者签名、文件哈希及签名清单中的 ID 和版本。
用 `build_bundle.py --assets <清单> --output <归档> --gpuworks <二进制>` 组包时
执行相同校验。两条命令均可通过 `--gpuworks-config <server.yaml>` 指定信任自有
发布者的配置。安装器默认只读加载本机 GPUWorks 数据库中的信任更新、吊销和版本下限。
数据库位于自定义目录时传入 `--gpuworks-db <数据库路径>`。独立组包机也可用此参数
读取已导入签名信任更新的数据库。挂接时，目标控制端仍会检查其实际生效的信任、吊销和版本策略。
完整离线归档由宿主安装器处理，内含由 GPUWorks 直接安装的
`plugin/cloud-agent.gwpkg`。先在站点信任发布者，并按包 ID 在
`plugins.model_deployments` 授权已运行且兼容 Hermes 的模型部署。
客户门户通过工作空间 broker 使用该部署，无需创建模型 API key。

在解压目录使用绝对路径运行一体化安装：

```sh
systemd-run --user --wait --pty --unit=cloud-agent-offline-setup \
  -p MemoryMax=512M -p MemorySwapMax=0 -p CPUQuota=100% \
  -p RuntimeMaxSec=4800 -p TimeoutStopSec=15 \
  python3 /path/cloud-agent-offline/install.py \
  --gpuworks /path/to/gpuworks --controller http://127.0.0.1:8800 \
  --state /path/cloud-agent-runtime --name cloud-agent-offline \
  --sudo-password-file /path/to/private/sudo-password
```

首次运行输出签名包请求的权限与批准摘要。确认后在同一命令追加
`--approve <摘要>`。安装器依次安装插件、启动隔离 Cube VM、导入
Hermes 模板、保存插件配置并核对可用模型。管理员通过控制台开通
客户账户后，客户用邮箱和密码登录即可使用 Agent。权限预览不启动 VM。
环境已准备但挂接失败时，用原状态目录和参数重跑。如果插件已经配置，
保留已有节点，不重复创建 VM。

安装器提示输入 GPUWorks 管理员密码，自动化环境也可通过
`--password-file` 提供私有文件。示例中的 `--sudo-password-file` 是
已有的 0600 文件，只包含专用运行账户的 sudo 密码。密码文件不会复制
到虚拟机或分发包。免密 sudo 账户可以省略该参数。

分步部署仍可省略 `--controller`，准备运行环境后执行
`attach.py --gpuworks <控制端地址> --config <私有配置>`。

运行环境生成全新的 SSH 密钥、Cube API Key 和内部服务密码，保存在
0700 状态目录，绝不使用构建机的凭据、账户、历史或运行中 VM 磁盘。
CubeOps 的初始管理员密码通过其公开改密 API 替换，并验证默认密码失效；
该内部管理账户与 GPUWorks、用户门户的账户相互独立。
不同插件版本须使用升级入口。候选版本在启动握手前加载已有配置，校验失败会
恢复原版本和状态。首次安装无配置时可进入设置页。挂接可重试同一签名包，
已配置的执行节点会保留。
安装器遇到已有状态目录或服务会退出。失败时保留阶段、日志和资源，
不盲目重建沙箱、重新格式化磁盘或重复提交未知状态的模板构建。

默认开放 Agent 出站访问，仍只有显式的本机回环管理端口。要验证完全
离线安装，在 `install.py` 添加 `--offline-network`：QEMU 阻断互联网，
仅保留 SSH/Cube 管理转发和到本机 28842 模型 broker 的限定通路。
断网状态仍可运行本地模型任务；外网检索、下载或另装用户软件当然不可用。

## 运行和数据

完成后通过“设置 → 集成 → 插件管理”查看模型、执行节点、CPU/内存、账户与任务。
门户默认监听 `127.0.0.1:28842`，可在管理页登记通过专用域名和 HTTPS 反代提供的地址。
管理员开通客户账户后，门户首次登录默认使用 Hermes 和已授权的兼容模型。
默认 900 秒空闲后保存暂停，不删除账户、历史、文件或原生快照。

基础镜像路径、解压后的 QEMU、状态目录和服务 unit 均为持续运行依赖，
不能在安装成功后删除解压目录。备份应覆盖插件状态与 Cube VM 两块磁盘；
仅备份成果文件不足以恢复完整会话。停机前先由 GPUWorks 安全停用插件，
确认没有执行中或结果未知的任务，再在独立 VM 内执行正常关机。
不得强杀运行中的 VM 来节省空间，也不要以重启宿主 Docker 修复本模块。

内层插件包升级保留状态；执行节点替换不自动迁移已有会话。本包是全新
节点安装入口，不把旧节点缺失当作创建空白会话的理由。

## 版本与边界

- 插件：`bundle.json` 中声明的签名 .gwpkg，独立静态 Go 程序，管理与门户资源内嵌。
- CubeSandbox：0.7.3，commit `4411c96ba8658a959de34693f54f4918db2a432f`。
- Hermes：0.22.6，commit `f0d94882e89ab8d4098b5bb2f166adfb9ee0a0ab`。
- Hermes 镜像含已确认的 16K 小上下文兼容和前台执行补丁；不伪报模型
  上下文，不替换或量化用户模型。具体文件摘要见兼容清单。
- 只携带 CubeSandbox＋Hermes 运行资产。旧 OpenClaw 适配代码仍在插件
  中以保持已有数据兼容，不附带 OpenClaw 运行镜像。

首次部署的系统初始化和模板导入需要时间；日常会话从本地模板及暂停快照
恢复，不重新下载依赖。不能把单次较快恢复当作尾延迟已消除。

保留 Cube 原有组件启动依赖。空数据库的首次迁移在慢盘上可能触发组件
自动重试；安装器仅在各组件及 API 连续健康后宣告就绪，失败时保留日志。
日常恢复不重复这一部署阶段。首次冷库初始化的进一步加速仍未完成。
