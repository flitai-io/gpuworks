"""Bound inference work and request bytes for the lifetime of each HTTP response."""

import asyncio
from contextlib import asynccontextmanager
import json

from starlette.requests import ClientDisconnect, Request
from starlette.responses import JSONResponse


class AdmissionError(Exception):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


def validate_body(body):
    if not isinstance(body, dict):
        raise AdmissionError(400, 'Expected a JSON object')
    messages = body.get('messages', [])
    if not isinstance(messages, list):
        raise AdmissionError(400, 'messages must be an array')
    ids = body.get('input_ids')
    if (body.get('n', 1) != 1 or isinstance(body.get('prompt'), list)
            or isinstance(body.get('text'), list)
            or (isinstance(ids, list) and ids and isinstance(ids[0], list))):
        raise AdmissionError(400, 'Send one prompt and request one completion per call')
    params = body.get('sampling_params', {})
    if not isinstance(params, dict):
        raise AdmissionError(400, 'sampling_params must be an object')
    for limit in (body.get('max_tokens'), body.get('max_completion_tokens'), params.get('max_new_tokens')):
        if limit is not None and (type(limit) is not int or limit < 1):
            raise AdmissionError(400, 'Output token limit must be a positive integer')
    return any(isinstance(part, dict) and part.get('type') == 'image_url'
               for message in messages if isinstance(message, dict) and isinstance(message.get('content'), list)
               for part in message['content'])


class RequestAdmission:
    def __init__(self, app, *, max_body_bytes, max_inflight, max_queue, wait_timeout):
        self.app = app
        self.max_body_bytes = max_body_bytes
        self.capacity = max_inflight + max_queue
        self.wait_timeout = wait_timeout
        self.slots = asyncio.Semaphore(max_inflight)
        self.image_slot = asyncio.Semaphore(1)
        self.accepted = 0

    @asynccontextmanager
    async def reserve(self, slots):
        try:
            await asyncio.wait_for(slots.acquire(), timeout=self.wait_timeout)
        except asyncio.TimeoutError:
            raise AdmissionError(429, 'Inference admission timed out') from None
        try:
            yield
        finally:
            slots.release()

    async def __call__(self, scope, receive, send):
        if (scope['type'] != 'http' or scope['method'] != 'POST'
                or scope['path'] not in ('/v1/chat/completions', '/v1/completions')):
            return await self.app(scope, receive, send)
        request = Request(scope, receive)
        try:
            try:
                length = int(request.headers.get('content-length', '0'))
            except ValueError:
                raise AdmissionError(400, 'Invalid Content-Length') from None
            if length < 0:
                raise AdmissionError(400, 'Invalid Content-Length')
            if length > self.max_body_bytes:
                raise AdmissionError(413, 'Request body exceeds the configured byte limit')
            if self.accepted >= self.capacity:
                raise AdmissionError(429, 'Inference queue is full')
            self.accepted += 1
            try:
                async with self.reserve(self.slots):
                    raw = bytearray()
                    async for chunk in request.stream():
                        if len(raw) + len(chunk) > self.max_body_bytes:
                            raise AdmissionError(413, 'Request body exceeds the configured byte limit')
                        raw.extend(chunk)
                    try:
                        body = json.loads(raw)
                    except (ValueError, RecursionError):
                        raise AdmissionError(400, 'Invalid JSON') from None
                    del raw
                    image = validate_body(body)
                    request.state.inference_body = body
                    if image:
                        async with self.reserve(self.image_slot):
                            return await self.app(scope, receive, send)
                    return await self.app(scope, receive, send)
            finally:
                self.accepted -= 1
        except ClientDisconnect:
            return
        except AdmissionError as error:
            response = JSONResponse({'error': {'message': str(error), 'code': error.status}},
                                    status_code=error.status)
            await response(scope, receive, send)
