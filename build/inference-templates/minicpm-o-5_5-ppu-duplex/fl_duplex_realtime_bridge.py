#!/usr/bin/env python3
"""Lightweight OpenAI /v1/realtime + /health + /v1/models bridge for FlagOS fl-duplex/1."""
from __future__ import annotations

import argparse
import asyncio
import base64
import json
import os
import struct
import time
import uuid

import numpy as np
import uvicorn
import websockets
from fastapi import FastAPI, WebSocket, WebSocketDisconnect
from fastapi.responses import JSONResponse

INPUT_RATE = 16000
FRAME_SAMPLES = 320  # 20 ms at 16 kHz
INPUT_HDR = struct.Struct("!Q")
OUTPUT_HDR = struct.Struct("!QQII")

app = FastAPI()
BACKEND_WS = os.environ.get("DUPLEX_BACKEND_WS", "ws://127.0.0.1:8145/v1/duplex")
READY_FILE = os.environ.get("DUPLEX_READY_FILE", "")
SERVED_MODEL = os.environ.get("SERVED_MODEL_NAME", "MiniCPM-o-5_5")


@app.get("/health")
async def health():
    if READY_FILE and not os.path.exists(READY_FILE):
        return JSONResponse({"status": "starting"}, status_code=503)
    try:
        host_port = BACKEND_WS.split("://", 1)[1].split("/", 1)[0]
        host, port = host_port.rsplit(":", 1)
        _, writer = await asyncio.wait_for(asyncio.open_connection(host, int(port)), timeout=2.0)
        writer.close()
        await writer.wait_closed()
        return {"status": "ok"}
    except Exception as exc:
        return JSONResponse({"status": "unavailable", "error": str(exc)}, status_code=503)


@app.get("/v1/models")
async def models():
    return {
        "object": "list",
        "data": [
            {
                "id": SERVED_MODEL,
                "object": "model",
                "created": int(time.time()),
                "owned_by": "openbmb",
            }
        ],
    }


def _resample_i16(pcm_bytes: bytes, src_rate: int, dst_rate: int) -> bytes:
    if src_rate == dst_rate or not pcm_bytes:
        return pcm_bytes
    x = np.frombuffer(pcm_bytes, dtype="<i2").astype(np.float32)
    if len(x) == 0:
        return b""
    n_out = max(1, int(round(len(x) * dst_rate / src_rate)))
    idx = np.linspace(0, len(x) - 1, n_out, dtype=np.float32)
    y = np.interp(idx, np.arange(len(x), dtype=np.float32), x)
    return np.clip(np.round(y), -32768, 32767).astype("<i2").tobytes()


@app.websocket("/v1/realtime")
async def realtime(ws: WebSocket):
    await ws.accept()
    sid = f"sess_{uuid.uuid4().hex[:16]}"
    input_hz = 24000
    sample_offset = 0
    buf = bytearray()
    resp_id = f"resp_{uuid.uuid4().hex[:12]}"
    item_id = f"item_{uuid.uuid4().hex[:12]}"
    backend_started = False

    async with websockets.connect(BACKEND_WS, max_size=None, ping_interval=None) as backend:
        await ws.send_json(
            {
                "type": "session.created",
                "session": {
                    "id": sid,
                    "model": SERVED_MODEL,
                    "modalities": ["audio", "text"],
                    "input_audio_format": "pcm16",
                    "output_audio_format": "pcm16",
                },
            }
        )

        async def ensure_started(tools=None):
            nonlocal backend_started
            if backend_started:
                return None
            req = {"type": "session.start", "protocol": "fl-duplex/1", "input_mode": "audio"}
            if tools:
                req["tools"] = tools
            await backend.send(json.dumps(req))
            ready_raw = await asyncio.wait_for(backend.recv(), timeout=15.0)
            backend_started = True
            return json.loads(ready_raw)

        async def flush_pcm(final: bool = False):
            nonlocal sample_offset
            chunk_bytes = FRAME_SAMPLES * 2
            while len(buf) >= chunk_bytes:
                part = bytes(buf[:chunk_bytes])
                del buf[:chunk_bytes]
                await backend.send(INPUT_HDR.pack(sample_offset) + part)
                sample_offset += FRAME_SAMPLES
            if final:
                if buf:
                    n_samp = len(buf) // 2
                    if n_samp > 0:
                        await backend.send(INPUT_HDR.pack(sample_offset) + bytes(buf[: n_samp * 2]))
                        sample_offset += n_samp
                    buf.clear()
                if sample_offset == 0:
                    zero = b"\x00" * chunk_bytes
                    for _ in range(50):
                        await backend.send(INPUT_HDR.pack(sample_offset) + zero)
                        sample_offset += FRAME_SAMPLES
                await backend.send(json.dumps({"type": "input.end", "samples": sample_offset}))

        async def pump_backend():
            nonlocal resp_id, item_id
            while True:
                if not backend_started:
                    await asyncio.sleep(0.02)
                    continue
                try:
                    msg = await backend.recv()
                except Exception:
                    break
                if isinstance(msg, bytes):
                    if len(msg) <= OUTPUT_HDR.size:
                        continue
                    pcm24k = msg[OUTPUT_HDR.size :]
                    await ws.send_json(
                        {
                            "type": "response.audio.delta",
                            "response_id": resp_id,
                            "item_id": item_id,
                            "delta": base64.b64encode(pcm24k).decode("ascii"),
                        }
                    )
                else:
                    ev = json.loads(msg)
                    et = ev.get("type", "")
                    if et == "unit":
                        txt = ev.get("text") or ev.get("spoken") or ""
                        if txt:
                            await ws.send_json(
                                {
                                    "type": "response.audio_transcript.delta",
                                    "response_id": resp_id,
                                    "item_id": item_id,
                                    "delta": txt,
                                }
                            )
                        if ev.get("voice_end"):
                            await ws.send_json(
                                {
                                    "type": "response.audio.done",
                                    "response_id": resp_id,
                                    "item_id": item_id,
                                }
                            )
                            await ws.send_json(
                                {
                                    "type": "response.done",
                                    "response": {"id": resp_id, "status": "completed"},
                                }
                            )
                            resp_id = f"resp_{uuid.uuid4().hex[:12]}"
                            item_id = f"item_{uuid.uuid4().hex[:12]}"
                    elif et == "speech.confirmed":
                        await ws.send_json({"type": "input_audio_buffer.speech_started"})
                    elif et == "audio.interrupted":
                        await ws.send_json({"type": "response.cancelled", "response_id": resp_id})
                    elif et == "session.done":
                        await ws.send_json(
                            {"type": "response.done", "response": {"id": resp_id, "status": "completed"}}
                        )
                        break
                    elif et == "session.error":
                        await ws.send_json(
                            {"type": "error", "error": {"message": ev.get("reason", "duplex error")}}
                        )
                        break

        pump_task = asyncio.create_task(pump_backend())
        try:
            while True:
                raw = await ws.receive_text()
                ev = json.loads(raw)
                et = ev.get("type", "")
                if et == "session.update":
                    sess = ev.get("session") or {}
                    if isinstance(sess.get("input_sample_rate"), int):
                        input_hz = sess["input_sample_rate"]
                    await ensure_started(sess.get("tools"))
                    await ws.send_json(
                        {
                            "type": "session.updated",
                            "session": {
                                "id": sid,
                                "model": ev.get("model") or SERVED_MODEL,
                                "modalities": ["audio", "text"],
                                "input_audio_format": "pcm16",
                                "output_audio_format": "pcm16",
                            },
                        }
                    )
                elif et == "input_audio_buffer.append":
                    await ensure_started()
                    pcm = base64.b64decode(ev.get("audio", ""))
                    buf.extend(_resample_i16(pcm, input_hz, INPUT_RATE))
                    await flush_pcm(final=False)
                elif et == "input_audio_buffer.commit":
                    await ensure_started()
                    await flush_pcm(final=True)
                    await ws.send_json({"type": "input_audio_buffer.committed", "item_id": item_id})
                elif et == "response.cancel":
                    if backend_started:
                        await backend.send(json.dumps({"type": "response.cancel"}))
                elif et == "response.create":
                    await ensure_started()
                    await ws.send_json(
                        {"type": "response.created", "response": {"id": resp_id, "status": "in_progress"}}
                    )
        except WebSocketDisconnect:
            pass
        finally:
            pump_task.cancel()


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default="0.0.0.0")
    ap.add_argument("--port", type=int, default=8000)
    args = ap.parse_args()
    uvicorn.run(app, host=args.host, port=args.port, log_level="info")


if __name__ == "__main__":
    main()
