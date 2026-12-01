"""An OpenAI-compatible fake for structured output and tool calls (api.md §13 tests).

It answers like vLLM where the studio relies on it:

* ``response_format: {"type": "json_schema", ...}``: ``json_mode="support"`` returns exactly the JSON
  object (constrained); ``"reject"`` answers 400 with vLLM's error body (an engine without guided decoding);
  ``"ignore"`` accepts the parameter and answers free text;
* without ``response_format`` (prompt mode) the JSON comes wrapped in prose and a code fence, and one
  question gets broken JSON, so lenient parsing and parse failures are exercised;
* ``tools``: ``tools_mode="support"`` returns ``tool_calls`` (``finish_reason: tool_calls``);
  ``"not_enabled"`` answers ``tool_choice=auto`` with vLLM's 400 (``--enable-auto-tool-choice``);
  ``"text"`` writes the call into the content like a deployment without a tool-call parser.
"""

import json
import re
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List

AUTO_TOOL_ERROR = ('"auto" tool choice requires --enable-auto-tool-choice and --tool-call-parser to be set')
RF_ERROR = 'response_format json_schema is not supported by this server'

# question keyword -> (answer, reasoning); multiple-choice answers are letters
ANSWERS = {
    'boiling point': 'B', 'colour of the sky': 'A', 'many legs': 'C',
    'capital of France': 'Paris', '2 + 3': '5', 'largest planet': 'Saturn',
}
BROKEN = 'largest planet'  # prompt mode answers this one with broken JSON

# question keyword -> tool calls (None = answer in text)
CALLS = {
    'weather in Paris': [('get_weather', {'city': 'Paris', 'unit': 'celsius'})],
    'weather in Tokyo': [('get_weather', {'city': 'Tokyo', 'unit': 'celsius'})],  # expected fahrenheit
    'convert 100 USD': [('get_weather', {'city': 'USD'})],                        # wrong function
    'Say hello': None,                                                             # correctly no call
    'time is it': [('get_time', {'timezone': 'Europe/Paris'})],                    # should not call
    'Berlin and Rome': [('get_weather', {'city': 'Rome'}), ('get_weather', {'city': 'Berlin'})],
    'What is the weather': [('get_weather', {'city': 'Paris'})],                  # probe
}


class FakeStructuredOpenAI:

    def __init__(self, json_mode: str = 'support', tools_mode: str = 'support'):
        self.json_mode = json_mode
        self.tools_mode = tools_mode
        self.requests: List[Dict[str, Any]] = []
        self._lock = threading.Lock()
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), self._handler())
        self.url = f'http://127.0.0.1:{self.server.server_address[1]}/v1'
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    # -- answers ---------------------------------------------------------------------------

    @staticmethod
    def _prompt(body) -> str:
        parts = []
        for m in body.get('messages') or []:
            content = m.get('content')
            if isinstance(content, list):
                content = ' '.join(c.get('text', '') for c in content if isinstance(c, dict))
            parts.append(str(content or ''))
        return '\n'.join(parts)

    def _json_answer(self, prompt: str, schema: Dict[str, Any]) -> Dict[str, Any]:
        if '"ok"' in json.dumps(schema):
            return {'ok': True}
        props = schema.get('properties') or {}
        for key, answer in ANSWERS.items():
            if key in prompt:
                if 'city' in props:  # a custom schema used by the tests
                    return {'city': answer, 'temperature': 21.5, 'tags': ['sunny', 'warm']}
                return {'reasoning': f'thinking about {key}', 'answer': answer}
        return {'reasoning': 'no idea', 'answer': 'A' if 'enum' in json.dumps(props.get('answer', {})) else '?'}

    def complete(self, body) -> tuple:
        """``(status, payload)``."""
        prompt = self._prompt(body)
        rf = body.get('response_format') or (body.get('extra_body') or {}).get('response_format')
        tools = body.get('tools')
        if tools:
            return self._tools(body, prompt)
        if rf:
            if self.json_mode == 'reject':
                return 400, {'error': {'message': RF_ERROR, 'type': 'BadRequestError', 'param': 'response_format',
                                       'code': 400}}
            if self.json_mode == 'support':
                schema = rf.get('json_schema', {}).get('schema') or {}
                return 200, self._completion(body, json.dumps(self._json_answer(prompt, schema)))
        if 'Reply with a single JSON object' in prompt:
            match = re.search(r'JSON Schema:\n(\{.*?\})\n', prompt, re.S)
            schema = json.loads(match.group(1)) if match else {}
            if BROKEN in prompt:
                return 200, self._completion(body, 'Here you go: {"reasoning": "hmm", "answer": "Jupiter"')
            answer = json.dumps(self._json_answer(prompt, schema))
            return 200, self._completion(body, f'<think>let me see</think>Sure.\n```json\n{answer}\n```\nDone.')
        for key, answer in ANSWERS.items():
            if key in prompt:
                return 200, self._completion(body, f'The answer is {answer}')
        return 200, self._completion(body, 'I do not know.')

    def _tools(self, body, prompt: str) -> tuple:
        if self.tools_mode == 'not_enabled' and body.get('tool_choice', 'auto') == 'auto':
            return 400, {'error': {'message': AUTO_TOOL_ERROR, 'type': 'BadRequestError', 'param': None, 'code': 400}}
        calls = None
        for key, value in CALLS.items():
            if key in prompt:
                calls = value
                break
        if body.get('tool_choice') == 'none':
            calls = None
        if calls is None:
            return 200, self._completion(body, 'Hello! No tool needed.')
        if self.tools_mode == 'text':
            text = ''.join(f'<tool_call>\n{json.dumps({"name": n, "arguments": a})}\n</tool_call>' for n, a in calls)
            return 200, self._completion(body, text)
        tool_calls = [{'id': f'call_{i}', 'type': 'function',
                       'function': {'name': n, 'arguments': json.dumps(a)}} for i, (n, a) in enumerate(calls)]
        return 200, self._completion(body, None, tool_calls)

    @staticmethod
    def _completion(body, content, tool_calls=None) -> Dict[str, Any]:
        message: Dict[str, Any] = {'role': 'assistant', 'content': content}
        if tool_calls:
            message['tool_calls'] = tool_calls
        return {'id': 'chatcmpl-fake', 'object': 'chat.completion', 'created': 0,
                'model': body.get('model', 'fake-model'),
                'choices': [{'index': 0, 'finish_reason': 'tool_calls' if tool_calls else 'stop', 'message': message}],
                'usage': {'prompt_tokens': 10, 'completion_tokens': 5, 'total_tokens': 15}}

    def _handler(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_GET(self):
                self._send({'object': 'list', 'data': [{'id': 'fake-model', 'object': 'model'}]})

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers.get('Content-Length', 0))) or b'{}')
                status, payload = fake.complete(body)
                with fake._lock:
                    fake.requests.append({'body': body, 'status': status})
                self._send(payload, status)

            def _send(self, obj, status=200):
                data = json.dumps(obj).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

        return Handler
