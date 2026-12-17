# Kunlun P800 Deployment

The field build identified eight KL3 OAM cards on each of two nodes. Qwen3.8-27B on one card with the SWR r2 runner returned the correct streamed answer through the console. Cross-node RDMA and PP were outside this run. When xpu-smi runs on the host, the agent also checks host sysfs for both OAM and PCIe.

## Current Capabilities

P800 PCIe / KL3 uses vendor `kunlunxin` and framework `xre`. Validated runtimes are Docker and nerdctl on Linux amd64; runveil is not enabled. This combination supports whole-card TP (Tensor Parallelism), PP (Pipeline Parallelism) and engine DP (Data Parallelism). The image and model must support the chosen combination; cross-node deployments also require the communication prerequisites below. PD, partitions, sleep and CPU weight offload (`cpu_offload_gb`) remain unavailable. Platform replicas, engine DP and cross-node TP are distinct topologies. The single-card profile section describes OAM device admission and model validation.

Reuse the host’s existing Docker daemon. Independent sockets/data roots do not isolate host networking. Do not launch another dockerd with `--bridge=none` in the same network namespace: it can remove the existing `docker0`. Image and inference testing does not require restarting Docker; offline probes use container-level `--network none`.

Native discovery uses `xpu-smi -q -x`. It repairs only the observed closing-tag typo within process_info; other malformed XML fails. Unknown ECC produces a telemetry warning without rejecting scheduling. Known uncorrectable ECC errors make that card unschedulable; peers remain reported. PCI inventory supplies cards omitted by the CLI. Inventory reads may use the command cache, but device injection freshly verifies UUID, PCI BDF, minor and sysfs character devices. The common compute-process inventory continuously reports occupancy.

Launch admission fails closed for unknown handwritten commands: when it cannot determine whether a command requests a restricted feature, evaluation/creation returns `LAUNCH_FEATURES_UNKNOWN` and the scheduler refuses with `launch_features_unknown`; an unknown command is not treated as requesting none of those features. Kunlun requires an explicit nonempty GPU selection rather than implicitly exposing every XPU. Device injection is authoritative for the current selection: managed XPU/XDR device mappings and conflicting runtime options from templates or user parameters are removed before the selected devices are injected, while unmanaged mappings such as `/dev/infiniband` are preserved.

GPUWorks single-node device injection verifies and exposes only the selected XPUs and control device. It does not require XDR, RDMA devices, IPC_LOCK or relaxed memlock. The image and local multi-card communication combination still require validation; this does not promise arbitrary image compatibility. Single-node multi-GPU BKCL collectives cannot use `lo`: launch assembly uses the real non-loopback interface reported on the node's management network, and the agent derives `BKCL_SOCKET_IFNAME`. A multi-GPU launch without a usable interface fails before container creation; single-GPU launches are unaffected.

## P800 OAM hardware slices on Docker

On a Linux amd64 Docker trial node, sign in as an administrator and open **GPU Devices → Physical GPUs**. Find the 96 GiB P800 OAM parent. Verify the node, card index and PCI address, then choose **Split into dGPUs** in the dGPU column. Choose **4 × 24 GiB** or **2 × 48 GiB**. Reserve the card exclusively during maintenance and rule out external processes, VMs and other schedulers. The agent needs write access to the driver's SR-IOV interface. Wait for inventory refresh before selecting an idle VF.

Stop all instances on the parent and wait for their resources to be released. Select **Restore whole GPU** in the same row to remove all VFs. To reuse just one VF, stop its instance. If verification fails, inspect the devices and agent logs before retrying. Both Web operations await hardware validation. The earlier two-instance test used four preconfigured VFs.

The node page shows each VF's capacity and its parent PCI address. Select the Qwen3-0.6B 24 GiB VF profile and pin each deployment to a different VF on the same parent. Each instance owns its VF exclusively. XRE enforces its fixed memory limit. Compute and bandwidth are shared. A stopped or deleted instance releases its VF for reuse. Drain every instance on the parent before returning it to whole-card service.

Qwen3-0.6B OAM whole-card and VF profiles share the XRE vLLM r3 image. Build or import it on each node first. Existing site profiles retain their saved image. Select r3 explicitly when deploying them. The original r2 timed out during warmup with this configuration. See the [Docker VF template](../../build/inference-templates/kunlun-oam-docker-vf/README.md) for the build and catalog import procedure. Once a deployment holds a VF, the dGPU inventory shows the instance and its hardware limit. Administrators change pool sizes during maintenance. Running instances keep their original hardware limits. Import the 48 GiB diagnostic profile separately. Both profiles use a fixed 2,048-token context.

## Images and Model Profiles

The **Images → System** catalog provides **vLLM · XRE**, with XRE `5.0.21.46`, vLLM `0.25.1`, and Linux amd64. Its immutable reference is `gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r1`; the catalog lists public copies, so these profiles do not require private-registry credentials. Complete the [image release requirements](../../build/runner-images/xre/README.md) before publishing this tier.

The built-in catalog includes P800 profiles for Qwen3-0.6B and Qwen3.8-27B. Search for the model and select Qwen to see **Kunlun P800 single GPU · BF16 weights / FP16 compute**. These profiles retain original BF16 weights and load them for FP16 computation. This is not weight quantization and does not claim that every operator supports BF16. Validate the model/image combination before changing precision. The 27B profile is marked **Text** and uses `--language-model-only`; it does not claim a verified vision path.

Each built-in profile uses one 96 GiB-class P800 PCIe. The [schema 4 trial packages](../../build/inference-templates/kunlun-oam-trial/README.md) provide OAM profiles that require one card on one node. Before creating the container, the agent checks the KL3 architecture, PCI identity and device nodes. Model matching and device admission have regression coverage. The current single-card OAM profiles still need end-to-end validation with their exact images.

If an older deployment repeatedly reports `Kunlun device is not a supported P800 PCIe/KL3`, upgrade the control plane and then upgrade the agent on its compute node. Retry after the node reconnects. An `unknown` XRE driver advisory means no compatibility rule is available for that combination and allows deployment to proceed.

The recipe sets `--max-num-batched-tokens` to 256. Long inputs require multiple chunked-prefill iterations, so time to the first token grows with input length. An 8192-token context limit does not mean that a long prompt is processed in one iteration; revalidate memory and graph settings before increasing the batch budget.

For new deployments, the Qwen3.8-27B r1 profile defaults to `enforce_eager` Off and uses the PIECEWISE configuration below, including 18 `splitting_ops`. This default targets one 96 GiB P800 PCIe, an 8192-token context, at most one sequence, and capture size `[1]`. The compilation backend named `eager` does not mean that `enforce_eager` is On.

The Qwen3-0.6B P800 single-card profile defaults to PIECEWISE [1] and retains its 2048-token context and single-sequence test budget. Updating the catalog does not change existing deployments automatically. To revert to eager mode, restore the complete previous eager configuration and evaluate it again. Setting `enforce_eager` to On alone does not establish validation of its combination with the Graph configuration below.

```json
{
  "mode": 3,
  "cudagraph_mode": "PIECEWISE",
  "backend": "eager",
  "cudagraph_capture_sizes": [
    1
  ],
  "pass_config": {
    "fuse_norm_quant": false,
    "fuse_act_quant": false
  },
  "splitting_ops": [
    "vllm::unified_attention_with_output",
    "vllm::unified_mla_attention_with_output",
    "vllm::mamba_mixer2",
    "vllm::mamba_mixer",
    "vllm::short_conv",
    "vllm::linear_attention",
    "vllm::plamo2_mamba_mixer",
    "vllm::qwen_gdn_attention_core",
    "vllm::gdn_attention_core_xpu",
    "vllm::olmo_hybrid_gdn_full_forward",
    "vllm::kda_attention",
    "vllm::sparse_attn_indexer",
    "vllm::rocm_aiter_sparse_attn_indexer",
    "vllm::deepseek_v4_attention",
    "vllm::hpc_rope_norm_forward",
    "vllm::unified_kv_cache_update",
    "vllm::unified_mla_kv_cache_update",
    "vllm::gdn_attention_core"
  ]
}
```

Register the model directory containing `config.json` and weight shards, using the profile's repository identity: `Qwen/Qwen3-0.6B` or `Qwen/Qwen3.8-27B`. For weights distributed as an archive, extract it on the node first, then register the extracted model directory. In Deploy, select that model and Kunlunxin, confirm the profile, image and precision, then evaluate and create. The catalog does not bundle image layers or weights; offline nodes must prepare both.

The Qwen4-35B-A3B-FP8 XRE r2 profile uses one OAM GPU with TP1, PP1 and automatic context. The N-gram PLE worker rejected TP1/PP2 at startup, and its FP8 embedding also requires TP1. When online and local registrations share a name, check the source and ready node count on the model card. One single-GPU run took 17 min 05 s from creation to readiness, including 14 min 12 s loading weights. This path omits the generic loading estimate and retains its startup deadline.

Existing private environments can still use the [importable package](../../build/inference-templates/kunlun-p800/README.md) through **Inference Templates → Import Templates**. Do not upload a Docker image archive there. The package adds user profiles pinned to a private image digest; it neither replaces built-in profiles nor registers an image series. To register another validated image, use **Images → Custom → Add Custom Image** and select vLLM, XRE, its actual framework version, and amd64. System and custom catalogs have separate tabs.

1. Prepare the same verified image on both nodes. Record immutable digests, engine version and the actual Python/entrypoint paths. CUDA-compatible fields do not establish native runtime support.
2. Register local weights with their full repository identity, such as `deepseek-ai/DeepSeek-R1-Distill-Qwen-7B`. A short directory name is not a repository identity. Existing files can be registered correctly without copying or downloading them.
3. A spec’s `weights.sources[].repo_id` must match the model’s `source_id`; set `gpus.vendor` to `kunlunxin` and match the card names supported by that spec. Missing specs or mismatched identities leave the Web form without a compatible profile.
4. Use the image's verified direct entrypoint `/opt/vllm025-venv/bin/vllm serve` with explicit dtype, context and memory settings. The agent sets both `XPU_VISIBLE_DEVICES` and `CUDA_VISIBLE_DEVICES` from each node’s allocation. Both are `0,1` for two cards per node and `0` for one card per node.
5. A single-card spec may fix TP=1. A cross-node placement resolver checks local card count but leaves global TP to the deployment: two nodes with two cards each use TP=4, PP=1, nnodes=2, not TP=2 from the resolver.

## Qwen3.8-Flash-Next on eight OAM devices

Allocate eight 96 GiB P800 OAM devices on one node. Set TP to 8, PP and engine DP to 1, and the replica count to 1. Use a non-loopback interface on the serving node for local collectives. Check the instance launch configuration for eight device mappings and the value `0,1,2,3,4,5,6,7` in both visibility variables. If the first worker initializes and later ranks report an out-of-bounds device, check the actual allocation and agent version first.

In the field edition, select **single-node TP8 · public r2 · BF16 piecewise graphs** and the original BF16 weights. The preview should show the public SWR image `xre5.0.21.46-vllm0.25.1-r2`, TP8, automatic context length, piecewise graph sizes 1 and 2, and disabled prefix caching. This profile omits MTP arguments. An older dense/MTP3 deployment using public r2 can fail on the first chat request because it lacks a SHORT_CONV copy function. Create a deployment with the public r2 profile and verify a streaming reply. Upgrades retain existing profiles and deployments. Once no deployments reference a legacy profile, remove it from the inference template's spec details if it is no longer needed.

For dense/MTP3 trials, use a custom Qwen4Exp image digest validated with the original BF16 weights. A customer reports that a custom vLLM 0.25.1 image on driver `5.0.21.46` supports a 262144-token context, `FULL_AND_PIECEWISE` capture, MTP=3 and prefix caching. That image also changes worker XPU context initialization order and graph operators. The command below builds a separate import package for the custom image.

The official inference catalog uses schema 3. Import the 27B multi-GPU and Qwen4 FP8 single-GPU trial profiles from separate catalog packages. Upgrade to a GPUWorks server that supports schema 4 before importing those profiles or this TP8 package. Schema 4 placement rules require the server to expose the runtime and parallel topology. From the GPUWorks source root, run the command below with `FLASH_NEXT_IMAGE` set to the qualified image repository and manifest digest. Confirm that the weights match the original revision pinned in the profile. Upload the package under **Inference templates → Import**, then select eight devices on one node or four on each of two nodes, with global TP8, PP1 and engine DP1. For two nodes select the host-RDMA network and follow the XDR and BKCL interface requirements below on each node. This experimental profile uses dense attention. Beyond the model’s sparse attention budget this changes the computation, so validate long-context quality separately. The placement resolver checks the requested node count and parallelism for a symmetric TP8 allocation. The profile requires Docker for direct access to the host verbs devices and uses host IPC. Provide sufficient shared memory on the host. It runs FP16 compute with an explicit `FULL_AND_PIECEWISE` graph mode, a 64-sequence limit, MTP=3, prefix caching and multimodal input. Check the effective mode and replay in the worker logs during acceptance. Full graph replay reduces host dispatch for the whole decode step. Piecewise graphs reuse the remaining computation when some operators need a graph break. Speculative decoding consumes extra state and workspace, so record acceptance rates and available KV capacity alongside throughput.

```bash
python3 build/inference-templates/kunlun-flash-next-tp8/build.py --image "$FLASH_NEXT_IMAGE" --output /tmp/flash-next-oam-tp8.tgz
```

After changing the image, verify that all ranks initialize and produce correct text. Test long context, prefix reuse, tool calls and image/video inputs individually. If workers stall while establishing XCCL connections, retain the first error from each rank and the device logs. Stop the deployment gracefully and clean up only resources known to belong to the instance.

### OAM field trials and log collection

Installation and upgrade of the field edition add the Qwen3-0.6B, public r2 Flash-Next, and GLM-5.3-Flash profiles. Qwen3.8-27B and Qwen4-35B-A3B-FP8 each have a separate package. On a server that supports schema 4, upload the corresponding package under **Inference templates → Import**. Previously imported user profiles with the same names retain their settings.

| Model | One node | Two nodes |
|---|---|---|
| Qwen3-0.6B | One GPU, or the multi-GPU profile at TP2/4/8 | Select the multi-node profile |
| [Qwen3.8-27B (import)](../../build/inference-templates/kunlun-oam-trial/README.md) | The 32-sequence OAM profile accepts TP1/2/4/8 | The same profile accepts two nodes |
| [Qwen4-35B-A3B-FP8 (import)](../../build/inference-templates/kunlun-qwen4-oam/README.md) | r2, one GPU, TP1/PP1, automatic context | The r2 PLE loader cannot shard across GPUs |
| Qwen3.8-Flash-Next | Public r2 with eight GPUs at TP8 | Import a separate trial package for a custom image, with four GPUs per node at total TP8/PP1 |
| GLM-5.3-Flash | Custom 256K image with eight GPUs at TP8 | Trial profile with four GPUs per node at total TP8/PP1 |

Across two nodes, 0.6B and 27B accept one, two or four GPUs per node at total TP2/4/8, or one, two, four or eight per node at TP1/2/4/8 with PP2. Before a distributed run, verify the same weights and image on both nodes, select a host-RDMA network with XDR, and check each rank's `BKCL_RDMA_NICS`.

The Flash profiles use eight 96 GiB OAM GPUs. Both GLM layouts require the custom 256K image and the original weights registered as `GLM-5.3-Flash-BF16`. Two-node inference awaits hardware verification, including the image initialization barrier with four local workers per host.

If a trial stops, note the deployment ID, each rank's instance UUID and the failure time. In Settings, create a diagnostics bundle scoped to the deployment, nodes and time window. On each Docker node run the supplied `collect.py` with the actual socket, deployment ID, local instance UUID and a new output file. It records devices, network interfaces, engine events and the instance's communication parameters. Add `--include-engine-log` to include original log lines and review them before sharing. After container removal the collector still reports host facts; use the control-plane bundle for startup failures.

## Single-Node PP and DP

PP partitions one model by layer, passing intermediate activations between stages. DP starts multiple model replicas and distributes requests; each replica still shards its weights by TP × PP. vLLM requires TP × PP × DP GPUs in total. Increasing DP does not reduce per-replica weight memory. Platform replica count controls independent deployment units, not engine DP.

In Web, first select two free whole GPUs. PP2 uses TP=1, PP=2 and DP=1. DP2 uses TP=1, PP=1 and DP=2 (the data-parallel size in advanced parameters). Confirm evaluation allocates two GPUs and the command preview carries those degrees before creating. Neither single-node mode requires XDR. Multi-node mode retains XDR and compute-network checks even with DP.

The DP image must handle rank-sharded device mappings correctly: when `assigned_physical_gpu_ids` is set, it must not apply the DP offset to the local index again. Otherwise the second rank looks up index 1 in a one-device mapping and fails. Use an exact image containing this fix; enabling the platform capability does not repair the image. Single-node entrypoints must not inherit the build host's interface name. The agent validates and injects the BKCL interface uniformly; the template no longer sets BKCL communication parameters.

## Two-Node Communication Prerequisites

- Both nodes need working XDR compatible with their kernels, and this is a hard prerequisite for multi-node: `/dev/xdrdrv` must be a real character device, and a rank whose host lacks it fails during device injection with `accelerator runtime unavailable: Kunlun multi-node runtime requires XDR`, taking the whole multi-node unit with it. Such a node still comes online, is probed and is scheduled, and single-node work on it is unaffected, so an unmet prerequisite shows up only in multi-node. Confirm `modinfo xdr` answers and `/dev/xdrdrv` exists on every node before looking elsewhere. The agent only checks and exposes devices; it does not install, compile or load drivers, or alter KASLR/boot entries.
- Configure a reachable compute network and verify the inventory’s mapping among RDMA ports, interfaces and IPs. Inventory neither changes networking nor establishes measured bandwidth.
- The common network layer supplies `/dev/infiniband`, unlimited memlock, `IPC_LOCK` and `GLOO_SOCKET_IFNAME` for a host RDMA compute network. The Kunlun prober injects the selected XPUs, control device and XDR, derives the BKCL XDR/verbs switches and `BKCL_SOCKET_IFNAME`, and does not enumerate all HCAs or duplicate network arguments. The server populates `BKCL_RDMA_NICS` from each rank’s selected active RDMA ports, in rail order. Check both rank previews before creation. Sites that require a specific card-to-rail mapping can override the list in the deployment environment and verify it against each rank’s netdevs and cards. XDR must be a real character device. Multi-node launches explicitly refuse missing resolved resources or netdevs and finite memlock limits.
- `IPC_LOCK` and memlock relaxation serve communication-memory registration. Templates and host mounts use the common administrator trust model; do not add other GPUs or device directories.

Images must supply the corresponding RDMA userspace libraries and verified communication parameters. The platform does not introduce global defaults that bypass driver checks or modify kernel boot arguments. Check the supplier’s supported kernel, driver and image combinations before use.

## Validation and Boundaries

The built-in single-GPU configuration does not establish validation of multi-GPU or cross-node model and communication combinations. PP and engine DP are enabled capabilities, but the selected topology still requires validation. PD, sleep/wake and runveil are currently outside this image's supported scope.

For real-hardware acceptance, verify each node on one card first, then collective communication and two-node deployment. In Web, choose the correct profile, two nodes and TP=4/PP=1; check each rank’s command and model/image acquisition source, then health, ordinary HTTP, SSE DONE and visible response text. A handshake or HTTP 200 alone does not prove a valid text response.

See the [vendor support matrix](../reference/support-matrix.md) for related boundaries.

The hardware catalog lists `Kunlunxin P800 PCIe` and `Kunlunxin P800 OAM` under the vendor `kunlunxin`. Each single-card profile matches its model’s branded catalog name and the name reported by the node. Hardware identity feeds capability selection as runtime and model combinations are validated. Partition availability comes from the dynamic partition capability check; there is no static Partition feature axis. The engine Profile still defines engine PD modes. Vendor restrictions are defined only in the accelerator capability table; `ProfileForTarget` derives the modes available on that target from it.

The 27B profile defaults to an 8192-token input/output budget and one concurrent sequence. Longer contexts require memory evaluation and validation. Both Hugging Face and ModelScope sources pin original, unquantized weights to a revision. The shared model retains its multimodal metadata; Playground reads serving launch arguments and offers only text input for a `--language-model-only` deployment, without changing other deployments of those weights.

<!-- translation-source-sha256: 95bb7d33738da26e5493868639b091eacbd89654bc08fc5512c448a2fffef090 # Kunlun P800 Deployment -->

<!-- translation-source-sha256: 13717a67e2c0f4cc16db077c3931c502511c917e96df9278c0338bcb519fe98c ## Current Capabilities -->

<!-- translation-source-sha256: 08eb5675d30666a3bf41d400af727f9c2effcf590752cacfd9e6ebfabe08b435 ## P800 OAM hardware slices on Docker -->

<!-- translation-source-sha256: 1d26b6c413fa7d26a8e6aa567cd8271c8e284b73e856166bf79dc4ec90e411eb ## Images and Model Profiles -->

<!-- translation-source-sha256: 49ab167a445225495d77f3345487f994f1784263575630c2f4654b8a45ec57c5 ## Qwen3.8-Flash-Next on eight OAM devices -->

<!-- translation-source-sha256: 854df3f59e7af138ad888a502cb135e4df61e3d349df1254e057b9b6677e2d6c ### OAM field trials and log collection -->

<!-- translation-source-sha256: a241e31c521891471db7a989f7852f23a75fe0b0da56263727aa66459467d28c ## Single-Node PP and DP -->

<!-- translation-source-sha256: bb1b3f9713e9fb1d3fee645c09bec311cf341cfa17ea3cac8bb24908956a6cc7 ## Two-Node Communication Prerequisites -->

<!-- translation-source-sha256: 922c777f38f24b7ff5f2892a1a9d64d7a06fc551aa0c4ac85a8cf46ecc8505ca ## Validation and Boundaries -->
