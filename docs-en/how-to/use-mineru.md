# Connect MinerU to a remote vision model

GPUWorks deploys the MinerU vision model, manages GPU resources and provides an
inference gateway. The MinerU client reads PDFs, renders pages, calls the model
and produces Markdown, JSON and images. Input PDFs and parsing results stay on
the machine running MinerU.

## Deploy the vision model

1. In **Inference Templates**, choose the model that matches your client version, then its NVIDIA recipe:

   | MinerU client | Inference template | Context limit |
   |---|---|---|
   | 4.5 (recommended) | `MinerU2.5-Pro-2605-1.2B` | 8192 tokens |
   | 2.7.6 | `MinerU2.5-2509-1.2B` | 16384 tokens |

2. Select the node, GPU resources and replicas, acquire the pinned weights and create a deployment.
3. Wait for the deployment to be running and confirm engine startup in the instance logs.
4. Note the deployment's **served model name** and create an **Inference service token** under **API Tokens**.

Choose the recipe for your client version and GPU. Only the Turing recipe for
2.7.6 requires the V1 override.

| MinerU client | NVIDIA GPU | Image | Logits processor interface |
|---|---|---|---|
| 4.5 | Turing or newer | `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` | vLLM default |
| 2.7.6 | Ampere or newer | `gpuworks/gpuworks-runner:cuda13.0-vllm0.34.0-r1` | Model Runner V2, supports the client's `no_repeat_ngram_size` |
| 2.7.6 | Turing | `gpuworks/gpuworks-runner:cuda12.9-vllm0.31.0-r2` | V1, keep `VLLM_USE_V2_MODEL_RUNNER=0` |

All recipes use FP16 and mount MinerU's logits processor offline from a template
asset to suppress repeated output in long tables. Startup requires no Python
package installation. Check the image's NVIDIA driver requirements and allow
for inference memory beyond the size of the weights.

A single-page PDF test with MinerU 2.7.6 and the Turing recipe on a Quadro RTX
8000 (SM 7.5) went through the GPUWorks gateway and produced Markdown with
both body text and a table.

The model exposes `/v1/chat/completions` for MinerU's specialized layout and
recognition prompts. A successful ordinary chat does not prove that PDF parsing
works; validate with the MinerU client below.

## Configure the parsing client

The Standard and Advanced tiers of MinerU 4.5 call the remote vision model and
also run small layout, text detection and formula models on the client. The small
models are downloaded on first use (about 433 MB for ONNX) and can run on CPU.
The client needs neither an NVIDIA GPU nor vLLM.

```bash
python3.12 -m venv .venv-mineru
. .venv-mineru/bin/activate
pip install 'mineru==4.5.3'

export MINERU_MODEL_VLM_SERVER_URL='https://<gpuworks-host>'
export MINERU_MODEL_VLM_MODEL='<served-model-name>'
export MINERU_MODEL_VLM_API_KEY='<gw-inference-token>'
```

Set `MINERU_MODEL_VLM_SERVER_URL` to the reachable control-plane URL; the client
appends `/v1/models` and `/v1/chat/completions`. Do not use a worker's engine port
or the console's `/api/v1/playground` endpoint. The model name must match the
deployment; set it explicitly so a multi-model gateway cannot select the wrong
model. A `gwp_` platform token cannot replace the inference token. The three
values can also go under `model.vlm` in `~/.mineru/config.yaml`.

When upgrading from 2.7 or 3.x, unset the older `MINERU_VL_API_KEY` and
`MINERU_VL_MODEL_NAME` first: the client refuses to run when they differ from the
new settings.

Check authentication and the model name, then parse a small PDF:

```bash
curl --fail-with-body "$MINERU_MODEL_VLM_SERVER_URL/v1/models" \
  -H "Authorization: Bearer $MINERU_MODEL_VLM_API_KEY"

mineru-kit parse ./example.pdf -o ./output.md --tier standard
```

Inspect the generated `output.md`. `--tier advanced` uses the same deployment and
spends more inference on each page; the `flash` and `basic` tiers do not call the
vision model. The client renders PDF pages into images and sends recognition
requests through the GPUWorks gateway to the model instance. Input and output
files are not platform-managed parsing tasks.

### Keep using the 2.7.6 client

If `MinerU2.5-2509-1.2B` is already deployed, keep the client version and commands
that go with it:

```bash
pip install 'mineru==2.7.6' 'mineru-vl-utils==0.2.8'

export MINERU_VL_MODEL_NAME='<served-model-name>'
export MINERU_VL_API_KEY='<gw-inference-token>'
mineru -p ./example.pdf -o ./output \
  -b vlm-http-client -u 'https://<gpuworks-host>'
```

Do not go back to 2.7.0: without local inference dependencies that release fails
with `No module named torch`; see
[MinerU #4300](https://github.com/opendatalab/MinerU/issues/4300).

## Inspect status and diagnose errors

Open **Deployments → Instances** for node, status and startup/runtime logs. GPU
and node details show memory and utilization. Gateway request records and token
usage help confirm the selected model was called; see
[Monitor metrics and logs](monitor-and-logs.md).

| Symptom | Check |
|---|---|
| 401 | Verify `MINERU_MODEL_VLM_API_KEY` (`MINERU_VL_API_KEY` for 2.7.6) is a valid inference service token |
| Missing or wrong model | Compare `/v1/models` with `MINERU_MODEL_VLM_MODEL` (`MINERU_VL_MODEL_NAME` for 2.7.6); do not select the first model implicitly |
| `conflicts with model.vlm` | Unset the older `MINERU_VL_API_KEY` and `MINERU_VL_MODEL_NAME` |
| 503 | Check for a starting/sleeping instance or offline node |
| Logits processor import failure | Inspect asset acquisition, digest verification and mount logs; use the matching vLLM image |
| Successful requests without correct Markdown | Inspect client logs/output, pinned client versions and the input PDF |
| Out of GPU memory | Adjust concurrency, GPU resources or context length; locate the failing stage in instance logs |

## Interface and scope

The recipe uses the existing [OpenAI-compatible gateway](../reference/openai-gateway.md).
It adds no PDF upload, parsing task management or result download API. Model
runtime logs and client-side PDF parsing logs remain in their respective environments.

See the [MinerU2.5-Pro model card](https://huggingface.co/opendatalab/MinerU2.5-Pro-2605-1.2B)
and [MinerU remote VLM configuration](https://opendatalab.github.io/MinerU/usage/model_source/).

<!-- translation-source-sha256: 643d0ad0e2555e4a066ce2c869cd14ac7ae8c807db140f08793e2a82965e33e9 # Connect MinerU to a remote vision model -->

<!-- translation-source-sha256: a7ee650d8e8b4ace3e0458c4ebe623f76e9ecb07a1dac3573a74824574fe2ed1 ## Deploy the vision model -->

<!-- translation-source-sha256: e4367313ccfe5b62a0568c57e9da047fcb1413a11ce56056c32e09421243aa91 ## Configure the parsing client -->

<!-- translation-source-sha256: 18b256b6d1d9d030995acb0843f011a8eac4c29d9b917eea3b6b418297cb8a73 ### Keep using the 2.7.6 client -->

<!-- translation-source-sha256: bc09f4d2a26e29d2ba4e84fa4978c90e8e2da1739a571e2895d6dd3288c59554 ## Inspect status and diagnose errors -->

<!-- translation-source-sha256: a6c56240dc83fd04ff73c119dc408bb05dcf986af7bcd4a6a144db5ed4626946 ## Interface and scope -->
