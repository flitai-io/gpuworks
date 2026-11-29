# Plugin administration, model calls, and maintenance

These capabilities use existing gwx/1 negotiation, signed routes, and the host connection. Plugins build and ship independently. Installation uses .gwpkg signatures, publisher trust, and permission approval.

## Administration iframe

A package selects `ui.admin_iframe@1` in `uses` or `requires` and declares `GET /ui` with `admin_session` and `html: true`. Settings lists those packages under Integrations, fetches their HTML through the authenticated plugin route, and displays it in a sandboxed iframe without same-origin privileges. The page receives a `gpuworks:plugin-connect` message and a MessagePort using the `gwx/1` protocol.

Requests are `{id, method, path, body}`. Replies carry `{id, status, body}` with a text response body. The console forwards only static, non-streaming `admin_session` routes in the package manifest. The plugin SDK verifies the route principal and action. An optional `GET /portal` yields `{"url":"https://portal.example.org"}` for the console to validate and show outside the iframe.

## Model calls

In `server.yaml`, administrators set `plugins.model_deployments` to a list of 1–64 deployment IDs for each authorized package ID. The package also declares the capabilities and corresponding permissions.

| Capability | Permission | Endpoint |
| --- | --- | --- |
| `host.model_catalog@1` | `read:model_catalog` | `GET /host/v1/models` returns allowed bindings and readiness reasons |
| `host.chat@1` | `svc:chat` | `POST /host/v1/deployments/{id}/chat/completions` accepts an OpenAI Chat Completions request |

Inference sends `Gwx-Instance` and `X-Gpuworks-Instance-Epoch`. The host checks package identity, permission approval, platform restrictions, and deployment scope. The gateway re-reads the exact replica's deployment, generation, readiness, and inference contract before forwarding and accounting. Offline or replaced instances, unknown context windows, and distributed and PD topologies are ineligible. The returned output budget is derived from the configured context window.

<!-- translation-source-sha256: a8b63d9b9b0d687641c4339d948fa1126ef5eafbcc8b323988ef92727e9eb626 # Plugin administration, model calls, and maintenance -->
<!-- translation-source-sha256: 7d07488be260e7673a1e3728e491e19c1db69b798c8585e7b157c91f7040da8d ## Administration iframe -->
<!-- translation-source-sha256: eaf13788b82cc87f8c9e06b3c17974e731292751d0c3752d25701f449c136393 ## Model calls -->
