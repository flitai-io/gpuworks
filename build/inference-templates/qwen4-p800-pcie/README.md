# Qwen4-35B-A3B on one Kunlunxin P800 PCIe

Import `qwen4-p800-pcie.yaml` from **Inference Templates → Import**. Select the experimental 192-token profile and one 96 GiB P800 PCIe. Use the full pinned Qwen/Qwen4-35B-A3B-FP8 snapshot, including its `tokenizer-compat/` directory. The model implementation ships in the XRE 5.0.21.46 / vLLM 0.25.1 r2 image. Its SWR source is pinned to the tested manifest digest.

Use a short text prompt, disable thinking for that request with `chat_template_kwargs: {"enable_thinking": false}`, and keep the chat template, prompt and output together within 192 tokens. For a smoke test ask “What is 6 times 7? Reply with only the number.” The recipe serves one active sequence. Additional requests queue. Longer contexts, vision and multi-card execution need separate validation.

The runner uses FP16 compute with the official FP8 checkpoint and keeps the n-gram embedding on the host. The graph configuration leaves request-dependent operations outside replay. Three MTP draft tokens require 32-token block alignment for the hybrid cache planner and synchronous scheduling for the first generation step. Loading the model took about five minutes and 67.35 GiB of device memory. Allow additional time for engine startup.

This profile is for testing short interactive requests. It answered two of four directed checks correctly, including the arithmetic smoke test. It failed an exact passphrase recall and a mixed arithmetic expression. The measured decoding rate does not establish answer quality.
