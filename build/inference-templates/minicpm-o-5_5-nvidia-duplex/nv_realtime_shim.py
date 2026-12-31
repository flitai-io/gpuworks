#!/usr/bin/env python3
"""Lightweight HTTP (/health, /v1/models) + WebSocket (/v1/realtime) shim
for FlagOS NVIDIA MiniCPM-o 5.5 (`sglang_fl.duplex`).

Accepts browser Origin headers, normalizes GPUWorks Realtime Playground
`session.update` payloads, and proxies OpenAI Realtime GA WebSocket traffic
to the local `sglang serve --model-type fl-duplex` backend.
"""
from __future__ import annotations

import argparse
import asyncio
import json
import os
import pathlib
from http import HTTPStatus
from typing import Any

ALLOWED_SESSION_KEYS = frozenset({"instructions", "tools", "tool_choice"})
IGNORED_CLIENT_EVENTS = frozenset({"response.create", "input_audio_buffer.commit"})


def sanitize_client_event(raw: str) -> tuple[str | None, str | None]:
    """Translate a client JSON event for `sglang_fl.duplex`.

    Returns `(forward_text, immediate_reply_text)`.
    """
    try:
        msg = json.loads(raw)
    except json.JSONDecodeError:
        return raw, None
    if not isinstance(msg, dict):
        return raw, None

    ev_type = msg.get("type")
    if ev_type in IGNORED_CLIENT_EVENTS:
        # Full-duplex server-VAD streams continuously; avoid upstream
        # `not_applicable` errors when OpenAI-style clients send these.
        return None, None

    if ev_type == "session.update":
        session = msg.get("session")
        if not isinstance(session, dict):
            session = {}
        filtered = {k: v for k, v in session.items() if k in ALLOWED_SESSION_KEYS}
        if not filtered:
            ack: dict[str, Any] = {
                "type": "session.updated",
                "session": {"type": "realtime"},
            }
            if "event_id" in msg:
                ack["event_id"] = msg["event_id"]
            return None, json.dumps(ack)
        cleaned: dict[str, Any] = {"type": "session.update", "session": filtered}
        if "event_id" in msg:
            cleaned["event_id"] = msg["event_id"]
        return json.dumps(cleaned), None

    return raw, None


def is_backend_ready(ready_file: str) -> bool:
    return bool(ready_file) and pathlib.Path(ready_file).is_file()


def build_http_response(path: str, ready_file: str, served_model: str) -> tuple[int, bytes] | None:
    """Return `(status, json_body)` for HTTP health/models probes, or None to upgrade WS."""
    clean_path = path.split("?", 1)[0]
    if clean_path in ("/health", "/healthz"):
        if is_backend_ready(ready_file):
            return HTTPStatus.OK, json.dumps({"status": "ok"}).encode("utf-8")
        return HTTPStatus.SERVICE_UNAVAILABLE, json.dumps({"status": "loading"}).encode("utf-8")
    if clean_path == "/v1/models":
        payload = {
            "object": "list",
            "data": [{"id": served_model, "object": "model", "owned_by": "openbmb"}],
        }
        return HTTPStatus.OK, json.dumps(payload).encode("utf-8")
    return None


async def run_server(host: str, port: int, backend_ws: str, ready_file: str, served_model: str) -> None:
    import websockets  # type: ignore[import-not-found]
    from websockets.datastructures import Headers  # type: ignore[import-not-found]
    from websockets.http11 import Response  # type: ignore[import-not-found]

    def process_request(_connection: Any, request: Any) -> Any:
        resp = build_http_response(request.path, ready_file, served_model)
        if resp is None:
            return None
        code, body = resp
        return Response(
            code,
            HTTPStatus(code).phrase,
            Headers([("Content-Type", "application/json"), ("Content-Length", str(len(body)))]),
            body,
        )

    async def handle_ws(client_ws: Any) -> None:
        if not is_backend_ready(ready_file):
            await client_ws.close(code=1013, reason="backend still loading")
            return
        async with websockets.connect(
            backend_ws,
            max_size=16 * 1024 * 1024,
            origin=None,
        ) as upstream_ws:

            async def c2u() -> None:
                async for msg in client_ws:
                    if isinstance(msg, bytes):
                        await upstream_ws.send(msg)
                        continue
                    forward, reply = sanitize_client_event(msg)
                    if reply is not None:
                        await client_ws.send(reply)
                    if forward is not None:
                        await upstream_ws.send(forward)

            async def u2c() -> None:
                async for msg in upstream_ws:
                    await client_ws.send(msg)

            done, pending = await asyncio.wait(
                [asyncio.create_task(c2u()), asyncio.create_task(u2c())],
                return_when=asyncio.FIRST_COMPLETED,
            )
            for task in pending:
                task.cancel()
            for task in done:
                exc = task.exception()
                if exc is not None and not isinstance(exc, (asyncio.CancelledError, websockets.exceptions.ConnectionClosed)):
                    raise exc

    async with websockets.serve(
        handle_ws,
        host,
        port,
        process_request=process_request,
        max_size=16 * 1024 * 1024,
    ):
        await asyncio.Future()


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default=os.environ.get("DUPLEX_API_HOST", "0.0.0.0"))
    ap.add_argument("--port", type=int, default=int(os.environ.get("DUPLEX_API_PORT", "8000")))
    ap.add_argument("--backend-ws", default=os.environ.get("DUPLEX_BACKEND_WS", "ws://127.0.0.1:18145/v1/realtime"))
    ap.add_argument("--ready-file", default=os.environ.get("DUPLEX_READY_FILE", "/tmp/fl-run/ready.json"))
    ap.add_argument("--served-model-name", default=os.environ.get("SERVED_MODEL_NAME", "MiniCPM-o-5_5"))
    args = ap.parse_args()
    asyncio.run(run_server(args.host, args.port, args.backend_ws, args.ready_file, args.served_model_name))


if __name__ == "__main__":
    main()
