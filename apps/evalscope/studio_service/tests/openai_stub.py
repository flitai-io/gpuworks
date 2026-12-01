"""A small OpenAI-compatible server for tests (behaves like vLLM/the platform gateway on the paths used).

* ``GET /v1/models`` -> ``{"object": "list", "data": [{"id": ...}]}``;
* ``POST /v1/chat/completions`` -> a chat completion whose answer comes from a fixed table, with
  ``usage``; ``max_tokens`` is honoured as a length cap only for the 1-token connectivity test;
* with ``api_key`` set, a missing or wrong ``Authorization: Bearer`` gets 401 with the OpenAI error
  body; ``delay`` slows every completion (for stop tests); ``status`` forces an error status;
* every request is recorded (path, headers, body) so tests can assert what the client sent and
  count model requests (a resumed run must send none).
"""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional

ANSWERS = {
    'capital of France': 'Let me think. The answer is: Paris',
    '2 + 3': 'Simple arithmetic. The answer is: 5',
    'largest planet': 'I believe the answer is: Saturn',
}


class FakeOpenAI:
    def __init__(self, models=('fake-model', ), api_key: Optional[str] = None, delay: float = 0.0,
                 status: Optional[int] = None, models_payload=None):
        self.models = list(models)
        self.api_key = api_key
        self.delay = delay
        self.status = status
        self.models_payload = models_payload
        self.requests: List[Dict] = []
        self._lock = threading.Lock()
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), self._handler())
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        self.base_url = f'http://127.0.0.1:{self.port}/v1'
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def chat_requests(self) -> List[Dict]:
        with self._lock:
            return [r for r in self.requests if r['path'].endswith('/chat/completions')]

    def _handler(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, *args):
                pass

            def _record(self, body):
                with fake._lock:
                    fake.requests.append({'method': self.command, 'path': self.path, 'headers': dict(self.headers),
                                          'body': body})

            def _authorized(self):
                if fake.api_key is None:
                    return True
                if self.headers.get('Authorization') == f'Bearer {fake.api_key}':
                    return True
                self._send({'error': {'message': 'Incorrect API key provided', 'type': 'invalid_request_error',
                                      'code': 'invalid_api_key'}}, 401)
                return False

            def do_GET(self):
                self._record(None)
                if not self._authorized():
                    return
                if fake.status:
                    return self._send({'error': {'message': 'forced'}}, fake.status)
                if self.path.rstrip('/').endswith('/models'):
                    payload = fake.models_payload if fake.models_payload is not None else {
                        'object': 'list', 'data': [{'id': m, 'object': 'model', 'owned_by': 'test'} for m in fake.models]}
                    return self._send(payload)
                self._send({'error': {'message': 'not found'}}, 404)

            def do_POST(self):
                raw = self.rfile.read(int(self.headers.get('Content-Length') or 0))
                try:
                    body = json.loads(raw or b'{}')
                except ValueError:
                    body = None
                self._record(body)
                if not self._authorized():
                    return
                if fake.status:
                    return self._send({'error': {'message': 'forced'}}, fake.status)
                if not self.path.rstrip('/').endswith('/chat/completions') or not isinstance(body, dict):
                    return self._send({'error': {'message': 'not found'}}, 404)
                if fake.delay:
                    time.sleep(fake.delay)
                prompt = '\n'.join(str(m.get('content', '')) for m in body.get('messages', []))
                if '[LETTER]' in prompt or '$LETTER' in prompt:  # EvalScope's choice templates (en/zh)
                    prefix = '答案：' if '答案' in prompt else 'ANSWER: '
                    content = prefix + ('A' if 'capital of France' in prompt else 'C')
                else:
                    content = next((a for k, a in ANSWERS.items() if k in prompt), 'I do not know.')
                if body.get('max_tokens') == 1:
                    content = content[:1]
                self._send({
                    'id': 'chatcmpl-fake', 'object': 'chat.completion', 'created': int(time.time()),
                    'model': body.get('model', ''),
                    'choices': [{'index': 0, 'finish_reason': 'stop',
                                 'message': {'role': 'assistant', 'content': content}}],
                    'usage': {'prompt_tokens': 10, 'completion_tokens': 5, 'total_tokens': 15},
                })

            def _send(self, obj, status=200):
                data = json.dumps(obj).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

        return Handler
