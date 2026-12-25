# DeepSeek V4.1 Flash 1017 on P800 OAM

This directory provides an optional schema 3 catalog package (`source: user`)
for `w4a8-sglang-kunlun-oam-tp8-dspark-512k`, uploaded manually under
**Inference templates → Import**. Importing preserves unrelated site edits
and leaves the official catalog unchanged.

Use the SWR image
`swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r1` (SGLang 0.5.22,
Kunlun plugin 9c8b5d82, XRE 5.49.0.0). It supplies the Kunlun serve entry
point and hooks for serialized device initialization, synchronous weight
copies and vision. The installer does not distribute the image.
Register the baidu-aicapx W4A8 INT4 Dynamic directory as local model
`DeepSeek-V4.1-Flash-1017-W4A8-INT4-Dynamic`. Select that local copy
and one node with eight free 96 GiB P800 OAM cards. Check the selected
non-loopback collective interface in preview.

The long-context preset uses 524288 tokens, 16384-token prefill chunks,
96 active requests and 64 SWA prefix tails to balance cache reuse and
concurrency. Chunking can increase cold prefill latency. Allow 30 minutes
for loading and graph capture. On 2026-12-16 the imported profile using the local
`gpuworks-local/p800-dsv41:sglang-v0.5.22-web1216` image reached readiness in 681 seconds and streamed a correct arithmetic
answer through the web playground. Direct engine tests reached 144038
input tokens and 64 concurrent requests. The full configured limits
remain untested. Confirm the SWR release digest before deployment.
On a site with an existing profile, select the SWR image explicitly.

To build an importable schema 3 catalog package, run from the repository root
and import the resulting package under Inference Templates.

```sh
go run ./cmd/gpuworks-pack-catalog --catalog build/inference-templates/kunlun-dsv41/catalog --output /tmp/deepseek-v41-oam-web.tgz
```
