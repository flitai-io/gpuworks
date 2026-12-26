# Hy4.1-Flash Q3_K_M on RTX 4090 48GB — optional low-TPOT profile

Use the three [stock profiles](../../../internal/server/inferencecatalog/seed/catalog/models/xylolabs/hy4.1-flash-gguf/README.en.md) for an upstream llama.cpp deployment. This recipe adds the optional `q3km-llamacpp-rtx4090-48g-4gpu-1m-fast4` profile under the separate import ID `xylolabs/hy4.1-flash-gguf-fast4`. The separate ID preserves the built-in profiles and makes the locally built code an explicit operator choice.

## Build

Use Linux x86_64, Git, curl, GNU coreutils, CMake, Ninja, GCC 13, OpenSSL development headers, the CUDA 12.8 toolkit and a visible SM 89 GPU. Set `CUDACXX` if the desired nvcc is not first in PATH. Use a clean checkout with LF line endings. The output directory must be new and outside the checkout.

```sh
cd build/inference-templates/hy41-flash-rtx4090
bash build-runtime.sh /var/tmp/hy41-verify --verify-source
JOBS=8 bash build-runtime.sh /var/tmp/hy41-build
```

Both commands check the source archive for [llama.cpp b13559](https://github.com/ggml-org/llama.cpp/tree/6a72ead8115d17ffe8d37bd32d49cd1135548f96), apply the patch and verify eight source hashes. Set `LLAMA_TARBALL` to the absolute path of a cached b13559 source archive to work offline. The first command stops here and requires no GPU.

The full build also compares the pooled keys and attention masks with their reference implementations. The output is an executable runtime directory `hy41-fast4/` and an import file `fast4.yaml` in the output directory. The template pins the generated runtime manifest, so use the pair from one build. A rebuild with a different compiler or SDK can produce a different digest. [LICENSE.txt](LICENSE.txt) retains the upstream llama.cpp MIT notice. The weights carry their own [Tencent Hy License 1.0](https://huggingface.co/Xylolabs/Hy4.1-flash-GGUF/blob/43d19f372df885d74b6eb2ff8628e2627dfba9f4/LICENSE).

## Deploy

1. Select only the two Q3_K_M files shown in the [shard table](../../../internal/server/inferencecatalog/seed/catalog/models/xylolabs/hy4.1-flash-gguf/README.en.md#weights-and-memory). Verify their SHA-256 values. Copy the trusted `hy41-fast4/` directory next to them. Keep this directory operator-controlled.
2. Register that parent directory as a local model with source ID `local/Hy41-Q3KM-IQ4NL`. Use the read-only model mount. The container needs an executable writable `/tmp` for the verified copy of the runtime.
3. In **Inference templates → Import**, upload `/var/tmp/hy41-build/fast4.yaml`. The source file in this repository is unrendered and its digest check will fail. The launcher verifies the manifest against the template, stages the listed files and verifies the copies before execution. No executable is loaded from a public weights repository.
4. Select **four 48GB cards per replica on one node**, with two replicas for eight cards. Use least-request routing. Check `/health`, `/props` and a streamed `/v1/chat/completions` request. Compare deterministic output with stock before taking traffic. To roll back, select the stock four-card long profile.

## Scope and evidence

- @@ ggml dispatches the Hy4.1 four-cell pooling op through its internal CPU and CUDA op tables. The patch fuses gather, gate normalization and reduction, reuses stable normalized indexer keys, and shortens single-token mask and index handling. The flags in the optional profile enable these paths. Incremental keys require a single contiguous sequence and about 1.5 GiB per replica at the configured window. Keep one slot and context shifting off.
- On 2026-12-26 the patched b13559 runtime was exercised on 8 × RTX 4090 48GB, Linux x86_64, driver 580.178.04. The base image was `ghcr.io/ggml-org/llama.cpp:server-cuda-b13559` at index `sha256:8ea427ae20c168110d9c6cbbcb0bc9f0d4578ca9223d402906aa1910103e69e5`. The two local files were mounted together. The validated instance launched the runtime directly. This recipe adds verification and staging before launch.
- Ten CUDA pooling cases and 64 CPU/CUDA mask cases agreed with the reference. Six short greedy checks and all 220 generated tokens in a separate 200,000-token greedy check matched stock. These cases cover the tested workload only. See the model README for throughput, first-token costs and the saturated-queue probe timeout.
