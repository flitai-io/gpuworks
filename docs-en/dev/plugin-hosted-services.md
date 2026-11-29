# Plugin administration, model calls, and maintenance

These capabilities use existing gwx/1 negotiation, signed routes, and the host connection. Plugins build and ship independently. Installation uses .gwpkg signatures, publisher trust, and permission approval.

## Model calls

In `server.yaml`, administrators set `plugins.model_deployments` to a list of 1–64 deployment IDs for each authorized package ID. The package also declares the capabilities and corresponding permissions.

| Capability | Permission | Endpoint |
| --- | --- | --- |
| `host.model_catalog@1` | `read:model_catalog` | `GET /host/v1/models` returns allowed bindings and readiness reasons |
| `host.chat@1` | `svc:chat` | `POST /host/v1/deployments/{id}/chat/completions` accepts an OpenAI Chat Completions request |

Inference sends `Gwx-Instance` and `X-Gpuworks-Instance-Epoch`. The host checks package identity, permission approval, platform restrictions, and deployment scope. The gateway re-reads the exact replica's deployment, generation, readiness, and inference contract before forwarding and accounting. Offline or replaced instances, unknown context windows, and distributed and PD topologies are ineligible. The returned output budget is derived from the configured context window.

<!-- translation-source-sha256: a8b63d9b9b0d687641c4339d948fa1126ef5eafbcc8b323988ef92727e9eb626 # Plugin administration, model calls, and maintenance -->
<!-- translation-source-sha256: eaf13788b82cc87f8c9e06b3c17974e731292751d0c3752d25701f449c136393 ## Model calls -->
