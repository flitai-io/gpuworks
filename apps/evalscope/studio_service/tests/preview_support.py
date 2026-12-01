"""Helpers for the preview tests (importable from spawn children too).

* :class:`TokenizeServer` behaves like vLLM on the paths the length statistics use: ``GET /v1/models``
  lists the served model with ``max_model_len``; ``POST /tokenize`` (at the root, not under ``/v1``, as
  vLLM serves it) takes ``{"model", "messages", "add_generation_prompt", "chat_template_kwargs", "tools"}``
  and answers ``{"count", "max_model_len", "tokens", "token_strs"}``; a wrong model is 404 with vLLM's
  error body. ``gateway=True`` makes it a gateway that does not forward ``/tokenize`` (404 on every
  tokenize path) while ``/v1/models`` still answers. Counting rule (deterministic, documented for the
  assertions): whitespace words of every message + 2 per message + 1 for the generation prompt + 4 when
  ``enable_thinking`` is false (Qwen3's empty think block).
* :func:`make_tokenizer_dir` writes a tiny Hugging Face tokenizer (word level, with a chat template that
  honours ``enable_thinking``) and a ``config.json`` with ``max_position_embeddings``.
* :func:`sleepy` is a job target that sleeps (cancel tests).
"""

import json
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional


def vllm_count(messages, add_generation_prompt=True, kwargs=None) -> int:
    words = sum(len(str(m.get('content') or '').split()) for m in messages)
    n = words + 2 * len(messages) + (1 if add_generation_prompt else 0)
    if (kwargs or {}).get('enable_thinking') is False:
        n += 4
    return n


class TokenizeServer:
    def __init__(self, model='fake-model', max_model_len=50, gateway=False, delay=0.0, fail_marker=None):
        self.model = model
        self.max_model_len = max_model_len
        self.gateway = gateway
        self.delay = delay
        self.fail_marker = fail_marker
        self.requests: List[Dict] = []
        self._lock = threading.Lock()
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), self._handler())
        self.server.daemon_threads = True
        self.base_url = f'http://127.0.0.1:{self.server.server_address[1]}/v1'
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def tokenize_requests(self) -> List[Dict]:
        with self._lock:
            return [r for r in self.requests if r['path'].endswith('/tokenize')]

    def _handler(self):
        fake = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, *args):
                pass

            def _send(self, obj, status=200):
                data = json.dumps(obj).encode()
                self.send_response(status)
                self.send_header('Content-Type', 'application/json')
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def do_GET(self):
                with fake._lock:
                    fake.requests.append({'method': 'GET', 'path': self.path, 'body': None,
                                          'headers': dict(self.headers)})
                if self.path == '/v1/models':
                    return self._send({'object': 'list', 'data': [
                        {'id': fake.model, 'object': 'model', 'owned_by': 'vllm', 'root': '/model',
                         'max_model_len': fake.max_model_len}]})
                self._send({'detail': 'Not Found'}, 404)

            def do_POST(self):
                body = json.loads(self.rfile.read(int(self.headers.get('Content-Length') or 0)) or b'{}')
                with fake._lock:
                    fake.requests.append({'method': 'POST', 'path': self.path, 'body': body,
                                          'headers': dict(self.headers)})
                if self.path != '/tokenize' or fake.gateway:
                    return self._send({'detail': 'Not Found'}, 404)
                if body.get('model') != fake.model:
                    return self._send({'object': 'error', 'message': f"The model `{body.get('model')}` does not exist.",
                                       'type': 'NotFoundError', 'param': None, 'code': 404}, 404)
                if fake.delay:
                    time.sleep(fake.delay)
                messages = body.get('messages') or []
                if fake.fail_marker and any(fake.fail_marker in str(m.get('content')) for m in messages):
                    return self._send({'object': 'error', 'message': 'boom', 'type': 'InternalServerError',
                                       'param': None, 'code': 500}, 500)
                n = vllm_count(messages, body.get('add_generation_prompt', True), body.get('chat_template_kwargs'))
                self._send({'count': n, 'max_model_len': fake.max_model_len, 'tokens': list(range(n)),
                            'token_strs': None})

        return Handler


CHAT_TEMPLATE = ("{% for m in messages %}<|{{ m['role'] }}|> {{ m['content'] }}\n{% endfor %}"
                 "{% if add_generation_prompt %}<|assistant|>"
                 "{% if enable_thinking is defined and enable_thinking is false %} empty think block{% endif %}"
                 "{% endif %}")


def make_tokenizer_dir(path: str, max_position_embeddings: Optional[int] = 64, chat_template: bool = True) -> str:
    import os

    from tokenizers import Tokenizer, models, pre_tokenizers

    os.makedirs(path, exist_ok=True)
    tok = Tokenizer(models.WordLevel({'[UNK]': 0, 'the': 1}, unk_token='[UNK]'))
    tok.pre_tokenizer = pre_tokenizers.WhitespaceSplit()
    tok.save(os.path.join(path, 'tokenizer.json'))
    config = {'tokenizer_class': 'PreTrainedTokenizerFast', 'unk_token': '[UNK]', 'model_max_length': 1000000}
    if chat_template:
        config['chat_template'] = CHAT_TEMPLATE
    with open(os.path.join(path, 'tokenizer_config.json'), 'w') as f:
        json.dump(config, f)
    if max_position_embeddings:
        with open(os.path.join(path, 'config.json'), 'w') as f:
            json.dump({'model_type': 'llama', 'max_position_embeddings': max_position_embeddings}, f)
    return path


def sleepy(payload, progress):
    progress.update(phase='sleeping', done=0, total=1)
    time.sleep(payload.get('seconds', 60))
    return {'slept': True}


def failing(payload, progress):
    raise RuntimeError('broken on purpose')
