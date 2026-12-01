"""A small OpenAI-compatible server for tests: fixed answers, a judge mode, request recording.

It behaves like the real API where the studio relies on it: ``GET /v1/models`` lists models,
``POST /v1/chat/completions`` needs ``Authorization: Bearer <key>`` when a key is configured (401
otherwise, with OpenAI's error body), and replies with the standard ``chat.completion`` shape.
"""

import json
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional

ANSWERS = {
    'capital of France': 'Let me think. The answer is: Paris',
    '2 + 3': 'Simple arithmetic. The answer is: 5',
    'largest planet': 'I believe the answer is: Saturn',
    'boiling point': 'At sea level it is 100 degrees. ANSWER: B',
    'colour of the sky': '<think>blue or green?</think>ANSWER: A',
    'many legs': 'A spider has 8 legs. ANSWER: C',
}


class FakeOpenAI:

    def __init__(self, api_key: Optional[str] = None, judge_reply: Optional[str] = None):
        self.api_key = api_key
        self.judge_reply = judge_reply  # fixed raw judge reply (e.g. not JSON) when set
        self.requests: List[Dict] = []
        self.counts = {'model': 0, 'judge': 0}
        self._lock = threading.Lock()
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), self._handler())
        self.url = f'http://127.0.0.1:{self.server.server_address[1]}/v1'
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def reply(self, messages: List[Dict]) -> tuple:
        prompt = '\n'.join(str(m.get('content', '')) for m in messages)
        if 'Reply with a single JSON object' in prompt:
            if self.judge_reply is not None:
                return 'judge', self.judge_reply
            if '"verdict"' not in prompt:
                return 'judge', json.dumps({'reasoning': 'fake judge rating', 'score': 0.8})
            pred = re.search(r'\[(?:Pred|回答|Predicted Answer)\]\n(.*?)\n', prompt, re.S)
            gold = re.search(r'\[(?:Gold|参考答案|Reference Answer)\]\n(.*?)\n', prompt, re.S)
            good = bool(pred and gold and gold.group(1).strip().lower() in pred.group(1).lower())
            labels = re.search(r'"verdict": exactly one of (.*)', prompt)
            options = re.findall(r'"([^"]+)"', labels.group(1)) if labels else ['A', 'B']
            if 'correct' in options:
                verdict = 'correct' if good else 'incorrect'
            elif 'A' in options:
                verdict = 'A' if good else 'B'
            else:
                verdict = options[0] if good else options[-1]
            return 'judge', json.dumps({'reasoning': f'fake judge: {verdict}', 'verdict': verdict})
        for key, answer in ANSWERS.items():
            if key in prompt:
                return 'model', answer
        return 'model', 'I do not know.'

    def _handler(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def _authorized(self) -> bool:
                if fake.api_key is None:
                    return True
                if self.headers.get('Authorization') == f'Bearer {fake.api_key}':
                    return True
                self._send({'error': {'message': 'Incorrect API key provided', 'type': 'invalid_request_error',
                                      'code': 'invalid_api_key'}}, 401)
                return False

            def do_GET(self):
                if not self._authorized():
                    return
                if self.path.rstrip('/').endswith('/models'):
                    self._send({'object': 'list', 'data': [{'id': 'fake-model', 'object': 'model'},
                                                           {'id': 'fake-judge', 'object': 'model'}]})
                else:
                    self._send({'error': {'message': 'not found'}}, 404)

            def do_POST(self):
                if not self._authorized():
                    return
                body = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))) or b'{}')
                if not self.path.rstrip('/').endswith('/chat/completions'):
                    self._send({'error': {'message': 'not found'}}, 404)
                    return
                kind, content = fake.reply(body.get('messages') or [])
                with fake._lock:
                    fake.counts[kind] += 1
                    fake.requests.append({'kind': kind, 'body': body, 'headers': dict(self.headers)})
                self._send({'id': 'chatcmpl-fake', 'object': 'chat.completion', 'created': 0,
                            'model': body.get('model', 'fake-model'),
                            'choices': [{'index': 0, 'finish_reason': 'stop',
                                         'message': {'role': 'assistant', 'content': content}}],
                            'usage': {'prompt_tokens': 10, 'completion_tokens': 5, 'total_tokens': 15}})

            def _send(self, obj, status=200):
                data = json.dumps(obj).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

        return Handler
