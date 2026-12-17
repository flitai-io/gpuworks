# P800 OAM · HAMi 显存份额 · 原生 Docker 试用

此配方基于 P800 OAM 整卡接入系列，适用于 Linux amd64、Docker、96 GiB P800 OAM 和 Qwen3-0.6B 原版 BF16，运行环境为 XRE 5.0.21.46 / vLLM 0.25.1。整卡、24 GiB 服务档和 48 GiB 诊断档共用 r3。此版使用 HAMi v2.11.0 昆仑后端的 trimMemory 和 FitVXPU 两段上游代码。它们以 MiB 为单位决定取整和同卡可容纳的请求。GPUWorks 在普通 Docker 节点分配驱动已建立的 SR-IOV VF。显存边界由昆仑驱动实施。控制端、Agent、容器均可在没有 Kubernetes、kubelet 或 HAMi webhook 的环境运行。VF 池在维护窗口中创建，生命周期长于推理容器。

## 1. 选择卡和档位

在专用测试节点运行以下只读检查。记录驱动版本、PF 的稳定 PCI 地址、设备号、原有模式和作业，保存一份测试前的 xpu-smi 清单。HAMi 给出的前置版本为驱动 5.0.21.16 及以上、xpu-container-toolkit 1.0.2-1 及以上。该要求不能单独证明某个组合支持原生 Docker。

```sh
xpu-smi
xpu-smi --help
./gpuworks-hami-xpu-plan 16384 24576
./gpuworks-hami-xpu-plan 32768 49152
```

前一组输出 vf_count=4、per_vf_mib=24576，后一组为 2、49152。同一张物理卡的实例需取整到同一档，24 GiB 与 48 GiB 混用会被拒绝。驱动总句柄预算也需核对，官方示例为每节点 32 个，PF 本身也占用句柄。

若已有匹配的空闲池，直接进入第 2 步。否则管理员先取得目标卡独占维护窗口，排除其他控制端、业务容器、VM 或其他调度器持卡。在 GPU 设备 → 物理 GPU 核对父卡 PCI 地址，点“创建 dGPU”，选 4 × 24 GiB 或 2 × 48 GiB。等待新布局上报。全部子卡释放后在父卡行点“恢复整卡”。本次增加的 Web 操作需要 Agent 可写 sriov_numvfs，尚待真机验收。操作结果不明时请先读回设备状态（BDF 换成现场值），不要盲目重试。

```sh
PF=0000:03:00.0
cat "/sys/bus/pci/devices/$PF/sriov_numvfs"
ls -l "/sys/bus/pci/devices/$PF"/virtfn*
xpu-smi -q -x
```

PF 应报告 P800 OAM，子设备应报告 P800 VF、唯一 UUID 和 minor、各 24576 或 49152 MiB。检查每个 VF 的 physfn 指回同一个 PF。Agent 还会核对 PCI 身份、驱动映射和字符设备号。驱动缺数据时保留日志，此版不会把整卡作为后备设备。

## 2. 从 GPUWorks Web 创建两个实例

在测试环境同时升级本包的控制端和 linux/amd64 Agent，保留两端旧版本供恢复，沿用原测试服务参数及 Docker 端点。混合节点的手选 VF 匹配在控制端执行，VF 的 PCI 身份和字符设备在 Agent 启动容器前核验。新版测试控制端首次启动或升级会安装 24 GiB 服务档。支持推理目录 schema 4 的旧版 OAM 测试控制端可从 Web 手动导入。先确认节点显示各个 P800 OAM VF 的容量，已切分的父卡不可调度。用同一份已就位 Qwen3-0.6B 权重，分别创建 A、B 两个部署。选与计划相符的 Docker 单切片档，每个部署一张卡，手选同一父卡下两个不同 VF 的 index。已有分配和释放均走 GPUWorks 的整设备分配记录，不能同时启用其他分配器管理这组 VF。

检查每个部署日志里的 GPUWorks verified VF 行。启动前会读取容器中的字符设备、XRE 的逻辑设备数和 PCI 地址、Torch 的实际总显存。BDF 和容量都须与本实例的授权吻合。若库缺少符号或运行时报告整卡则启动失败。两个部署应分别流式回答 2 + 3，检查实际内容与结束帧，保存镜像 ID、模型 revision、PF、两个 VF 和容器 ID。这组短问答沿用整卡 0.6B 基线的 2048 上下文和 1 个活跃序列，仅用于隔离验收。

两个 VF 档设置 `XPU_FORCE_SHARED_DEVICE_CONTEXT=0`。Agent 核验 VF 后注入 `GPUWORKS_XPU_VF_BDF` 和 `GPUWORKS_XPU_VF_BYTES`。r3 仅在这两个值标识 24 或 48 GiB VF、存在请求级随机数生成器且同时提供 top-k 和 top-p 张量时，在 CPU 上过滤并把分数送回原设备。整卡保持 r2 的采样路径。请勿手填 VF 身份变量。

2026-12-09 的单实例 A/B 在 Linux amd64 Docker 上进行，两组使用同一张 96 GiB P800 OAM 的同一个 24 GiB VF、Qwen3-0.6B 原版 BF16 权重和 FP16 计算。原 XRE 5.0.21.46 / vLLM 0.25.1 r2（镜像配置摘要 `sha256:a39a71380f695545ce61797b548de2a3758158ef9cb4b6df9f56fad2ecb03545`）加载权重后停在采样同步，180 秒未就绪。原镜像只读挂入修复后的采样插件（SHA-256 `6f6a3b70d11b7c5e2c03289cc13350e9207d389f40345f239035fa80e0bc809c`）后，101.8 秒就绪，贪心、无 seed 随机和带 seed 的 top-k/top-p 各有一次正确流式回复。VF24 的带种子 top-k/top-p 过滤在 CPU 上执行，每个输出 token 会搬运词表分数。

同日用内置该插件的 VF24 派生镜像（配置摘要 `sha256:7105f85f19e71a049c587d01f773dc9fd1546f0d6e0e688d7612d7d5c1beeb75`）验证了 Web 双实例及硬件显存限额。上述读数来自现场旧版本。当前提交的启动耗时、吞吐和双 VF 真机验收待复测。

2026-12-17 在同一台 P800 OAM 上用 Web 手选离线构建的 r3（配置摘要 `sha256:bcc226916e2e398d6048c6c69fe195d59e7507c6dde55375bfe589a08fde1cb3`），分别部署 Qwen3-0.6B 原版 BF16，FP16 计算、TP1。96 GiB 整卡和 24 GiB VF 各用省略 seed 和 seed=0 测试一次，四条均正确且流式正常结束。只有 VF 打印了 CPU 过滤日志。旧站点档位保留原镜像，部署时可手选 r3。

48 GiB 诊断档需要手动导入。两档均固定 2,048 token 上下文、1 个活跃序列和每批 256 token，用于短问答隔离诊断。48 GiB 的双实例真机验收仍待完成。用以下命令生成只含 48 GiB 档的归档，在「推理模板 → 导入」上传，不需要勾选覆盖已有模板。

```sh
go run ./cmd/gpuworks-pack-catalog \
  --catalog build/inference-templates/kunlun-oam-docker-vf/vf48/catalog \
  --output /tmp/p800-oam-vf48.tar.gz
```

已安装的 VF24 档和用户调优值会保留。在支持推理目录 schema 4 的旧版 OAM 测试控制端手动安装 VF24 时，可用同一打包命令把 `--catalog` 改为 `build/inference-templates/kunlun-oam-docker-vf/catalog`，另取包名。

整卡和 VF 档默认使用 `swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3`。发布后请核对 SWR 摘要。离线节点需要为已验证的本地镜像添加相同的完整标签。构建上下文为 `build/runner-images/xre/r3`，Dockerfile 默认固定公开 r2 manifest。使用该节点已授权的运行时和独立候选标签：

```sh
docker --host "$DOCKER_HOST" build --network=none \
  -t swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3 \
  build/runner-images/xre/r3
```

在 Web 的节点卡片和部署选卡器按父卡 PCI 地址确认兄弟 VF。每个实例按整设备独占一个 VF，无需再给它设置软件显存配额。实例持有 VF 后在 GPU → dGPU 页查看固定上限。若要改变份额，先释放同一父卡的全部 VF，由现场管理员在维护窗口重建池。

复测若再次超时，请在停止前分别保留 API server 与 EngineCore 的带时间戳日志、进程状态和容器内对实际监听端口的 `/health` 响应，并与 Agent 的探测时间对齐。在最后一条日志处区分模型加载、内存分析、KV cache 建池、图捕获和端口监听。单次 180 秒超时只能确认服务未按时就绪。

## 3. 确认可执行硬上限和独立回收

首选四等分布局，只部署 A、B，给物理卡保留足够余量。下列探针限在本轮的 A 中执行；DOCKER_HOST 指向现场已核对的测试 socket，A 为刚验证过的精确容器 ID。用镜像对应的 XRE 头文件和运行库编译 [原生限额探针](../../runtime-assets/probe/kunlun-native-quota.cc)，输出为 `native-quota`。程序核对 GPUWorks 的 VF 身份后，每次用原生 xpu_malloc 申请 256 MiB，出现原生 OOM 时持有 10 秒，然后释放。

```sh
docker --host "$DOCKER_HOST" cp ./native-quota "$A":/tmp/gw-native-quota
docker --host "$DOCKER_HOST" exec "$A" /tmp/gw-native-quota 24
```

分配期间持续请求 B，采样宿主 xpu-smi。通过条件为 A 的模型和探针合计逼近 24 GiB、物理卡仍有超过下一次申请的余量、A 返回原生 OOM、B 在压力期间仍完整出字。探针退出码 0 只说明观察到原生 OOM 和释放成功，仍需核对上述另外三项。释放后再请求 A。停止并删除 A，在 Web 让 C 复用原 VF，期间持续请求 B。补测对调启动顺序和 Agent 重启后的分配回读；保存各项现场结果。最后仅删除本轮创建的实例；持久 VF 池应保持原样直到管理员排空并恢复。试用结束后按现场计划恢复控制端、Agent 和本轮改过的 PF 模式，核对原业务、设备、网络状态。

[HAMi 昆仑源代码](https://github.com/Project-HAMi/HAMi/blob/de6be6a042a2fd1f4e46ad71cdf87270db3c382a/pkg/device/kunlun/vdevice.go) · [官方粒度和句柄预算](https://project-hami.io/docs/v2.10.0/userguide/kunlunxin-device/enable-kunlunxin-vxpu) · [公开 OAM PF / VF 容量记录](https://github.com/Project-HAMi/HAMi/issues/1548)
