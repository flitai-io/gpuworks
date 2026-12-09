# AMD gfx1151 inference templates

These profiles target one Linux AMD gfx1151 GPU on one node. The placement request uses the GPU capacity reported by the agent. On a 395 with a 64 GiB public GPU pool and 48 GiB GTT, the scheduler uses the verified GPU pool; a deployment with a 57.6 GiB scheduling budget cannot admit a 64 GiB profile.

| Model | Engine and weights | Web template source | GPU memory requested |
| --- | --- | --- | ---: |
| Qwen3.8-27B | Halogen HT4 | Built in | 32 GiB |
| Qwen3.8-27B | vLLM 0.34.0 BF16 | YAML import | 64 GiB |
| Qwen3.8-27B | SGLang 0.5.24.dev2437 BF16 | YAML import | 64 GiB |
| Inkling-2-Mini | Halogen HGN | Built in | 48 GiB |
| Inkling-2-Mini | CIRU / vLLM 0.34.0 fitted experts | YAML import | 88 GiB |
| Qwen3.8-Flash-Next | Halogen HGN v2 | Built in | 96 GiB |
| Qwen3.8-Flash-Next | Crucible 0.39.0 EXL3 | YAML import | 96 GiB |

1. In **Inference Templates**, import `rocm-models.yaml` once to add the four SWR profiles. A fresh installation already includes the three Halogen profiles.
2. Choose the model and format from the table. The two native BF16 engines share the same pinned weights. HGN, CIRU and EXL3 each require the checkpoint repository and revision declared in their template.
3. Select a matching online node, review its GPU budget and the resolved image, and create the deployment. Register local weights if already available; otherwise reserve enough disk for the full repository.
4. Once a replica is ready, select its served name in the Playground. CIRU supports per-chunk usage reporting. Crucible omits this stream option.

The four importable specs reference model-specific SWR images by tag and manifest digest. The Halogen specs reference official GHCR images. vLLM and SGLang leave maximum context, batching and graph execution to their engines. Each Halogen template sets a 32K context and eight slots. Crucible sets two streams and a 16K context, reserves 11 GiB host memory and places PLE on the host. CIRU keeps its launcher's defaults, including its 52 GiB KV allocation. Admission on a node with sufficient capacity still requires a compatible host driver and runtime.
