"""Small OpenAI chat adapter for a callable model with one mutable decode state."""

import argparse
import asyncio
import json
import logging
import threading
import time
import uuid
from pathlib import Path
from typing import Literal

import uvicorn
from fastapi import FastAPI, HTTPException, Request
from fastapi.responses import PlainTextResponse, StreamingResponse
from pydantic import BaseModel, Field, ValidationError


class Message(BaseModel):
    role: Literal["system", "user", "assistant"]
    content: str | list[dict]


class Options(BaseModel):
    include_usage: bool = False


class Chat(BaseModel):
    model: str
    messages: list[Message] = Field(min_length=1, max_length=128)
    max_tokens: int | None = Field(None, ge=1, strict=True)
    max_completion_tokens: int | None = Field(None, ge=1, strict=True)
    temperature: float = Field(0.0, ge=0, le=2)
    top_p: float = Field(1.0, gt=0, le=1)
    n: Literal[1] = 1
    stream: bool = False
    stream_options: Options | None = None
    tools: None = None
    stop: None = None

    @property
    def limit(self):
        return self.max_completion_tokens or self.max_tokens or 256


async def parse(request: Request, name: str, context: int):
    buf = bytearray()
    async for part in request.stream():
        if len(buf) + len(part) > 6 * 1024 * 1024:
            raise HTTPException(413, "Request body exceeds 6 MiB")
        buf.extend(part)
    try:
        chat = Chat.model_validate_json(buf)
    except ValidationError as exc:
        raise HTTPException(400, "Invalid or unsupported chat request") from exc
    if chat.model != name:
        raise HTTPException(404, "Unknown model")
    if chat.max_tokens and chat.max_completion_tokens:
        raise HTTPException(400, "Specify only one output token limit")
    if chat.limit >= context:
        raise HTTPException(400, "Requested output leaves no room for a prompt")
    return chat


def create_app(backend, name):
    app = FastAPI(docs_url=None, redoc_url=None)
    slot = threading.Lock()

    counters = {"prompt_tokens_total": 0, "generation_tokens_total": 0}

    @app.get("/metrics")
    async def metrics():
        rows = [f"single_chat_requests_running {int(slot.locked())}"]
        rows.extend(f"single_chat_{key} {value}" for key, value in counters.items())
        return PlainTextResponse("\n".join(rows) + "\n")

    @app.get("/health")
    async def health():
        return {"status": "ok"}

    @app.get("/v1/models")
    async def models():
        return {"object": "list", "data": [{"id": name, "object": "model", "owned_by": "local"}]}

    @app.post("/v1/chat/completions")
    async def completions(request: Request):
        chat = await parse(request, name, backend.context)
        if not slot.acquire(blocking=False):
            raise HTTPException(429, "This single-sequence model is busy")
        loop = asyncio.get_running_loop()
        events = asyncio.Queue()
        cancelled = threading.Event()

        def run():
            def send(value):
                if not cancelled.is_set():
                    loop.call_soon_threadsafe(events.put_nowait, value)
            try:
                # One thread owns the entire generation, including inference mode.
                for item in backend.generate(chat, cancelled):
                    if cancelled.is_set():
                        break
                    send(item)
            except ValueError as exc:
                send(HTTPException(400, str(exc)))
            except Exception:
                logging.exception("Generation failed")
                send(HTTPException(500, "Model inference failed"))
            finally:
                slot.release()
                send(None)

        async def receive():
            event = await events.get()
            if isinstance(event, HTTPException):
                raise event
            if isinstance(event, int):
                counters["prompt_tokens_total"] += event
            elif event is not None:
                counters["generation_tokens_total"] += 1
            return event

        worker = threading.Thread(target=run, daemon=True)
        try:
            worker.start()
        except Exception:
            slot.release()
            raise
        try:
            # Validate and count the prompt before sending HTTP 200 for SSE.
            prompt_tokens = await receive()
        except BaseException:
            cancelled.set()
            raise
        common = dict(id="chatcmpl-" + uuid.uuid4().hex, created=int(time.time()), model=name)
        usage = dict(prompt_tokens=prompt_tokens, completion_tokens=0, total_tokens=prompt_tokens)

        async def responses():
            try:
                text = []
                reason = "length"
                if chat.stream:
                    yield dict(delta={"role": "assistant"}, finish_reason=None)
                while True:
                    step = await receive()
                    if step is None:
                        break
                    delta, eos = step
                    usage["completion_tokens"] += 1
                    usage["total_tokens"] += 1
                    if eos:
                        reason = "stop"
                    if delta:
                        if chat.stream:
                            yield dict(delta={"content": delta}, finish_reason=None)
                        else:
                            text.append(delta)
                if chat.stream:
                    yield dict(delta={}, finish_reason=reason)
                else:
                    yield dict(message={"role": "assistant", "content": "".join(text)}, finish_reason=reason)
            finally:
                cancelled.set()

        if not chat.stream:
            answer = [dict(index=0, **choice) async for choice in responses()]
            return dict(common, object="chat.completion", choices=answer, usage=usage)

        async def stream():
            def frame(choices, **extra):
                chunk = dict(common, object="chat.completion.chunk", choices=choices, **extra)
                return "data: " + json.dumps(chunk, ensure_ascii=False) + "\n\n"

            try:
                async for choice in responses():
                    yield frame([dict(index=0, **choice)])
                if chat.stream_options and chat.stream_options.include_usage:
                    yield frame([], usage=usage)
            except HTTPException:
                yield 'data: {"error":{"message":"Model inference failed"}}\n\n'
            finally:
                cancelled.set()
            yield "data: [DONE]\n\n"

        return StreamingResponse(stream(), media_type="text/event-stream")

    return app


def serve(factory):
    parser = argparse.ArgumentParser()
    parser.add_argument("--model", type=Path, required=True)
    parser.add_argument("--served-model-name", required=True)
    parser.add_argument("--host", required=True)
    parser.add_argument("--port", type=int, required=True)
    args = parser.parse_args()
    app = create_app(factory(args.model), args.served_model_name)
    uvicorn.run(app, host=args.host, port=args.port, access_log=False)
