# Kunlun P800 Deployment

## Current Capabilities

P800 PCIe / KL3 uses vendor `kunlunxin` and framework `xre`. Validated runtimes are Docker and nerdctl on Linux amd64; runveil is not enabled. This combination supports whole-card TP (Tensor Parallelism), PP (Pipeline Parallelism) and engine DP (Data Parallelism). The image and model must support the chosen combination; cross-node deployments also require the communication prerequisites below. PD, partitions, sleep and CPU weight offload (`cpu_offload_gb`) remain unavailable. Platform replicas, engine DP and cross-node TP are distinct topologies.

Reuse the host’s existing Docker daemon. Independent sockets/data roots do not isolate host networking. Do not launch another dockerd with `--bridge=none` in the same network namespace: it can remove the existing `docker0`. Image and inference testing does not require restarting Docker; offline probes use container-level `--network none`.

Native discovery uses `xpu-smi -q -x`. It repairs only the observed closing-tag typo within process_info; other malformed XML fails. Unknown ECC produces a telemetry warning without rejecting scheduling. Known uncorrectable ECC errors make that card unschedulable; peers remain reported. PCI inventory supplies cards omitted by the CLI. Inventory reads may use the command cache, but device injection freshly verifies UUID, PCI BDF, minor and sysfs character devices. The common compute-process inventory continuously reports occupancy.

Launch admission fails closed for unknown handwritten commands: when it cannot determine whether a command requests a restricted feature, evaluation/creation returns `LAUNCH_FEATURES_UNKNOWN` and the scheduler refuses with `launch_features_unknown`; an unknown command is not treated as requesting none of those features. Kunlun requires an explicit nonempty GPU selection rather than implicitly exposing every XPU. Device injection is authoritative for the current selection: managed XPU/XDR device mappings and conflicting runtime options from templates or user parameters are removed before the selected devices are injected, while unmanaged mappings such as `/dev/infiniband` are preserved.

GPUWorks single-node device injection verifies and exposes only the selected XPUs and control device. It does not require XDR, RDMA devices, IPC_LOCK or relaxed memlock. The image and local multi-card communication combination still require validation; this does not promise arbitrary image compatibility. Single-node multi-GPU BKCL collectives cannot use `lo`: launch assembly uses the real non-loopback interface reported on the node's management network, and the agent derives `BKCL_SOCKET_IFNAME`. A multi-GPU launch without a usable interface fails before container creation; single-GPU launches are unaffected.

## Images and Model Profiles

The **Images → System** catalog provides **vLLM · XRE**, with XRE `5.0.21.46`, vLLM `0.25.1`, and Linux amd64. Its immutable reference is `gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r1`; the catalog lists public copies, so these profiles do not require private-registry credentials. Complete the [image release requirements](../../build/runner-images/xre/README.md) before publishing this tier.

The built-in catalog includes P800 profiles for Qwen3-0.6B and Qwen3.8-27B. Search for the model and select Qwen to see **Kunlun P800 single GPU · BF16 weights / FP16 compute**. These profiles retain original BF16 weights and load them for FP16 computation. This is not weight quantization and does not claim that every operator supports BF16. Validate the model/image combination before changing precision. The 27B profile is marked **Text** and uses `--language-model-only`; it does not claim a verified vision path.

These built-in profiles each accept exactly one 96 GiB `P800 PCIe`; general TP/PP/DP support is not acceptance for these model recipes. P800 OAM is unverified; changing the card name or widening the predicate does not establish compatibility.

For a first deployment, choose the single-card General profile. Leave context length, maximum active sequences and batched tokens unset, or override each independently. The public r1 image uses vLLM’s automatic context sizing based on model limits and available device memory.

The P800 Qwen3-0.6B and Qwen3.8-27B profiles enable prefix caching by default. Leave the batch token budget unset for the general 27B profile. On public XRE r1 a manual budget must fit at least one 784-token Mamba alignment block.

On one 96 GiB P800 PCIe with public XRE r1, original BF16 weights and FP16 compute, each arm ran three repeated-prefix requests at concurrency one with about 1,204 input and 96 output tokens, a 1,024-token batch budget and graph size `[1]`. Enabling prefix caching reused 784 tokens per request and reduced median time to first token from 438 ms to 184 ms (58%). In a separate run with caching off, changing only the graph sizes from `[1]` to `[1,2,4]` increased aggregate output from 38.29 to 95.07 tokens/s at concurrency four with 22 input and 96 output tokens per request. These single-card 27B results measure prefix reuse and graph replay separately.

On one 96 GiB P800 PCIe, General automatically fitted a 145,040-token serving context and completed a request with 2,304 input and 16 output tokens. For longer prompts, start with General and test the required length on the target card.

Qwen3-0.6B requests automatic context sizing and lets the engine set the sequence and batch token limits. It enables prefix caching and uses the V1 model runner with `PIECEWISE` graph replay (single-GPU capture sizes `[1,2,4]`). On the tested PCIe node, the public r1 image with the V2 runner and `FULL_DECODE_ONLY` failed in the Kunlun attention operator during warmup.

On one 96 GiB P800 PCIe, this 0.6B profile served a 2,304-token input with a 40,960-token model limit. With four concurrent requests (three waves, 64 input and 64 output tokens each), it produced 468.46 tokens/s. Changing only the capture sizes to [1] produced 119.59 tokens/s. The previous single-sequence eager configuration with prefix caching produced 20.66 tokens/s.

Updating the catalog does not change existing deployments automatically. To revert to eager mode, restore the complete previous eager configuration and evaluate it again. Setting `enforce_eager` to On alone does not establish validation of its combination with the Graph configuration below.

For new deployments, the Qwen3.8-27B r1 profile defaults to `enforce_eager` Off and uses the PIECEWISE configuration below, including 18 `splitting_ops`. This default targets one 96 GiB P800 PCIe, with single-stream decode capture size `[1]`. The compilation backend named `eager` does not mean that `enforce_eager` is On.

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

Register the model directory containing `config.json` and weight shards, using the profile's repository identity: `Qwen/Qwen3-0.6B` or `Qwen/Qwen3.8-27B`. Registration does not extract archives or copy weights. In Deploy, select that model and Kunlunxin, confirm the profile, image and precision, then evaluate and create. The catalog does not bundle image layers or weights; offline nodes must prepare both.

For Qwen3-0.6B with the private image, use the [importable package](../../build/inference-templates/kunlun-p800/README.md) through **Inference Templates → Import Templates**. Do not upload a Docker image archive there. The package adds a user profile pinned to a private image digest; it neither replaces built-in profiles nor registers an image series. To register another validated image, use **Images → Custom → Add Custom Image** and select vLLM, XRE, its actual framework version, and amd64. System and custom catalogs have separate tabs.

1. Prepare the same verified image on both nodes. Record immutable digests, engine version and the actual Python/entrypoint paths. CUDA-compatible fields do not establish native runtime support.
2. Register local weights with their full repository identity, such as `deepseek-ai/DeepSeek-R1-Distill-Qwen-7B`. A short directory name is not a repository identity. Existing files can be registered correctly without copying or downloading them.
3. A spec’s `weights.sources[].repo_id` must match the model’s `source_id`; set `gpus.vendor` to `kunlunxin` and match the `P800 PCIe` card name. Missing specs or mismatched identities leave the Web form without a compatible profile.
4. Use the image's verified direct entrypoint `/opt/vllm025-venv/bin/vllm serve` with explicit dtype, context and memory settings. The agent injects container-logical `XPU_VISIBLE_DEVICES`, and the template's `CUDA_VISIBLE_DEVICES=${LOCAL_VISIBLE_DEVICES}` also uses container-logical indexes. Do not mistake host indexes for container-logical indexes.
5. A single-card spec may fix TP=1. A cross-node placement resolver checks local card count but leaves global TP to the deployment: two nodes with two cards each use TP=4, PP=1, nnodes=2, not TP=2 from the resolver.

## Single-Node PP and DP

PP partitions one model by layer, passing intermediate activations between stages. DP starts multiple model replicas and distributes requests; each replica still shards its weights by TP × PP. vLLM requires TP × PP × DP GPUs in total. Increasing DP does not reduce per-replica weight memory. Platform replica count controls independent deployment units, not engine DP.

In Web, first select two free whole GPUs. PP2 uses TP=1, PP=2 and DP=1. DP2 uses TP=1, PP=1 and DP=2 (the data-parallel size in advanced parameters). Confirm evaluation allocates two GPUs and the command preview carries those degrees before creating. Neither single-node mode requires XDR. Multi-node mode retains XDR and compute-network checks even with DP.

The DP image must handle rank-sharded device mappings correctly: when `assigned_physical_gpu_ids` is set, it must not apply the DP offset to the local index again. Otherwise the second rank looks up index 1 in a one-device mapping and fails. Use an exact image containing this fix; enabling the platform capability does not repair the image. Single-node entrypoints must not inherit the build host's interface name. The agent validates and injects the BKCL interface uniformly; the template no longer sets BKCL communication parameters.

## Two-Node Communication Prerequisites

- Both nodes need working XDR compatible with their kernels, and this is a hard prerequisite for multi-node: `/dev/xdrdrv` must be a real character device, and a rank whose host lacks it fails during device injection with `accelerator runtime unavailable: Kunlun multi-node runtime requires XDR`, taking the whole multi-node unit with it. Such a node still comes online, is probed and is scheduled, and single-node work on it is unaffected, so an unmet prerequisite shows up only in multi-node. Confirm `modinfo xdr` answers and `/dev/xdrdrv` exists on every node before looking elsewhere. The agent only checks and exposes devices; it does not install, compile or load drivers, or alter KASLR/boot entries.
- Configure a reachable compute network and verify the inventory’s mapping among RDMA ports, interfaces and IPs. Inventory neither changes networking nor establishes measured bandwidth.
- The common network layer supplies `/dev/infiniband`, unlimited memlock, `IPC_LOCK` and `GLOO_SOCKET_IFNAME` for a host RDMA compute network. The Kunlun prober injects the selected XPUs, control device and XDR, derives the BKCL XDR/verbs switches and `BKCL_SOCKET_IFNAME`, and does not enumerate all HCAs or duplicate network arguments. The deployment environment must also provide `BKCL_RDMA_NICS`, the selected cards' RDMA netdev list. XDR must be a real character device. Multi-node launches explicitly refuse missing resolved resources or netdevs and finite memlock limits.
- `IPC_LOCK` and memlock relaxation serve communication-memory registration. Templates and host mounts use the common administrator trust model; do not add other GPUs or device directories.

Images must supply the corresponding RDMA userspace libraries and verified communication parameters. The platform does not introduce global defaults that bypass driver checks or modify kernel boot arguments. Check the supplier’s supported kernel, driver and image combinations before use.

For single-node Qwen3.8-27B TP8, select one host, eight whole 96 GiB P800 PCIe cards, TP8, PP1 and engine DP1. Verify eight-rank all-reduce with the public XRE r1 image and the chosen cards. The text-only profile uses FP16 compute, prefix caching and automatic budgets. Hardware generation on this topology is pending.

The public r1 two-node General profile for 27B accepts TP2 or PP2 with one GPU per node, and TP4 or TP2×PP2 with two per node. Creation and rank command checks cover all four configurations. Hardware generation with this image is pending. Context, active sequences and batched tokens may be left unset. Evaluation displays each rank’s allocated physical GPUs, compute interface, RDMA rails and global degrees. It identifies the node when host RDMA or a usable port is missing, or a current agent reports XDR unavailable. Older agents still check XDR at launch.

The 27B two-node site-image TP8 (four GPUs per node) and TP2 (one per node) profiles use automatic context sizing and leave the active sequence and batch token limits to vLLM. Each setting can be overridden in Web. The TP8 Web chat and eight successful TP2 requests used a fixed 2048-token context. Check the engine startup result for the fitted length in auto mode. TP8 streamed the answer 42 using GPUs 4–7 on both hosts. For other wiring, qualify the four-card group on both hosts with the target image and interfaces, then select one set of physical indexes in Web that is valid on both nodes. With its earlier image, 0.6B PP2 completed Web chat on two GPUs in one node and reached readiness on two nodes with one GPU each.

## Validation and Boundaries

The built-in single-GPU configuration does not establish validation of multi-GPU or cross-node model and communication combinations. PP and engine DP are enabled capabilities, but the selected topology still requires validation. PD, sleep/wake and runveil are currently outside this image's supported scope.

For real-hardware acceptance, verify each node on one card first, then collective communication and two-node deployment. In Web, choose the correct profile, two nodes and TP=4/PP=1; check each rank’s command and model/image acquisition source, then health, ordinary HTTP, SSE DONE and visible response text. A handshake or HTTP 200 alone does not prove a valid text response.

See the [vendor support matrix](../reference/support-matrix.md) for related boundaries.

The hardware catalog displays `Kunlunxin P800 PCIe` and stores vendor `kunlunxin`; `NormalizeGPUName` removes the brand before spec matching, so the reviewed `^P800 PCIe$` predicate still matches. Hardware identity feeds capability selection as runtime and model combinations are validated. Partition availability comes from the dynamic partition capability check; there is no static Partition feature axis. The engine Profile still defines engine PD modes. Vendor restrictions are defined only in the accelerator capability table; `ProfileForTarget` derives the modes available on that target from it.

Both Hugging Face and ModelScope sources pin original, unquantized weights to a revision. The Qwen3.8-27B catalog declares text and image inputs, so Playground offers image upload. Send only text to this P800 profile because it uses `--language-model-only`.

<!-- translation-source-sha256: 7086d2fdebb1ac9fdf605e47cfe21bfc1899c159a23d00276789151f152be7ba # Kunlun P800 Deployment -->

<!-- translation-source-sha256: 7c94217e7c58d84cddbba35cd1d81faa3b0d15f6a20b5e528329a94d0b48f731 ## Current Capabilities -->

<!-- translation-source-sha256: 5400dfbbcd0f9be8bfd0a16f05a1e35521cd874caf1f85872db62b7f0118c6a8 ## Images and Model Profiles -->

<!-- translation-source-sha256: a241e31c521891471db7a989f7852f23a75fe0b0da56263727aa66459467d28c ## Single-Node PP and DP -->

<!-- translation-source-sha256: 2663640f55a47397f7f983dd18b90dd46c7fba0da7930978f4e29e2d27b3b66c ## Two-Node Communication Prerequisites -->

<!-- translation-source-sha256: 1e6f0265b44bcd8909e5b22c0207cab620adebfb359d83df1957c7a486032095 ## Validation and Boundaries -->
