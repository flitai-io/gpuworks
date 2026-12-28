ARG BASE=swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner@sha256:9a4bc028df50a8e65ab74f6bc58cc77b69c32ec5537a052e4217d91d9b528aa0
FROM ${BASE} AS patched
WORKDIR /opt/vllm025-venv/lib/python3.10/site-packages
COPY patch_sampler.py /tmp/patch_sampler.py
RUN echo '6c92ded8468f44d6df863a617ce588f132fa6df7031feecc0cc421702a41610e  vllm/v1/worker/gpu_model_runner.py' | sha256sum -c - \
 && echo 'be8c5087c5e8ebd8762f8fa58f39f6e2e8e008c88d06afdfa52e070a67669194  vllm_kunlun/v1/sample/ops/topk_topp_sampler.py' | sha256sum -c - \
 && /opt/vllm025-venv/bin/python /tmp/patch_sampler.py \
 && echo '050518459c58283838911b481b84b28474789536c425f736c6e05e41fa1a6e62  vllm_kunlun/v1/sample/ops/topk_topp_sampler.py' | sha256sum -c -

FROM ${BASE}
COPY --from=patched /opt/vllm025-venv/lib/python3.10/site-packages/vllm_kunlun/v1/sample/ops/topk_topp_sampler.py /opt/vllm025-venv/lib/python3.10/site-packages/vllm_kunlun/v1/sample/ops/topk_topp_sampler.py
