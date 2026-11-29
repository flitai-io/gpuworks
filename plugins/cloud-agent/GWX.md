# Hosted Agent 的 gwx/1 部署

本目录包含独立 Hosted Agent 业务模块。该构建使用 GPUWorks 的签名 .gwpkg 宿主以及两个继承的 HTTP/2 连接。旧版运维 README 记录原始 0.3.2 交付流程。新外层包的源码与挂接步骤见[离线安装手册](offline/README.md)。新宿主能力见[插件管理界面、模型调用与维护](../../docs/dev/plugin-hosted-services.md)。

## 构建与配置

使用仓库的 Go 工具链构建 `./cmd/cloud-agent`，再用 `./cmd/cloud-agent-package` 生成签名包。打包器接收 `--id`、`--version`、`--publisher`、`--arch`、`--binary`、`--cert`、`--key`、`--key-id` 和 `--out`。包 ID 使用证书授权的命名空间。生产签名密钥存放在私有发布环境。

在站点配置登记包 ID 和 GPUWorks 部署 ID，由管理员批准安装和启用。运行中的服务器使用 `POST /api/v1/plugins/install?approve=<hash>&enable=true`，安装请求体为 .gwpkg。安装批准及其他运维入口见[插件 CLI](../../docs/reference/cli.md#gpuworks-plugin)。

完整部署可通过[离线安装器](offline/README.md#安装)连续完成插件安装、Cube VM 部署、Hermes 模板导入和模型就绪检查。

插件监听 `127.0.0.1:28842`。在新建插件数据目录中放入权限为 0600 的 `portal.listen` 文件可显式选择监听地址。给独立用户门户配置专用 HTTPS origin，在管理员控制台的设置、集成、插件管理中登记该地址和 CubeSandbox 的 API、模板、权限及沙箱可达的 broker URL。

### 给客户开户

管理员完成执行节点配置并授权模型部署后，在插件管理页的「账户」区填写客户邮箱和初始密码，点击「开通使用者账户」。客户在独立门户用该邮箱和密码登录，即可选择授权的本地模型并发送任务。模型调用使用工作空间绑定的宿主权限。门户只接受已有账户登录，既有账户可继续使用。

## 运行数据

插件状态目录中包含 SQLite、配置、secret、附件和归档。CubeSandbox 的磁盘和原生快照由执行节点保存。维护操作遇到等待、执行或状态未确认的任务时会拒绝，任务收敛后可以重试。

已有 0.3.2 数据应先在副本上做迁移演练。旧版模型代次由旧宿主计算，复制数据库后须核对历史部署、实例和代次映射。应用无法确认旧绑定时停止派发并保留原记录。完整 r5 离线制品中的内层插件仍是旧签名格式。新外层包在 `plugin/cloud-agent.gwpkg` 位置携带签名插件，通过升级后的 `attach.py` 交互确认权限。重新发布前需重制制品并执行冷装验收。
