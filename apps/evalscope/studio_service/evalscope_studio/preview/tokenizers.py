"""Token counting for length statistics: where the tokenizer comes from, and the child job.

Sources, in the order ``mode=auto`` tries them (the first that works counts every sample):

1. ``endpoint`` — the model's own server: vLLM ``POST /tokenize`` with the chat ``messages`` (it applies
   the served chat template with ``add_generation_prompt`` and the task's ``chat_template_kwargs``, i.e.
   exactly the prompt the chat completion would build). Tried at ``<base without /v1>/tokenize`` and
   ``<base>/tokenize``; a gateway that does not forward the path answers 404 and the next source is used.
2. ``local`` — a Hugging Face tokenizer (``transformers`` is in the image) loaded from a local path, the
   ModelScope or Hugging Face cache, or downloaded into ``<library>/.cache/tokenizers`` (tokenizer files
   only, not weights) unless downloads are off; counts ``apply_chat_template(..., add_generation_prompt=True)``.
   Candidates: the requested tokenizer id, then the served name without the platform's ``-xxxx`` suffix.
3. ``estimate`` — characters to tokens by script (CJK ≈ 1.4 characters/token, others ≈ 3.4), marked
   as an estimate everywhere it is shown.

A sample the chosen source cannot count (e.g. one ``/tokenize`` request fails) is estimated and counted
in ``estimated_samples``. The context length comes from the endpoint (``max_model_len`` of
``/tokenize`` or ``/models``, vLLM) or the tokenizer's ``config.json`` (``max_position_embeddings``).
"""

import hashlib
import json
import math
import os
import re
import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any, Dict, List, Optional, Tuple

from .cache import counts_path, iter_samples
from .render import message_text

ESTIMATE_VERSION = 'estimate-v1'
ENDPOINT_TIMEOUT = 15.0
PROBE_TIMEOUT = 5.0
ENDPOINT_WORKERS = 8
TOKENIZER_PATTERNS = ['tokenizer*', 'vocab*', 'merges.txt', '*.tiktoken', 'special_tokens_map.json', 'config.json',
                      'generation_config.json', 'chat_template*', '*.jinja']
_PLATFORM_SUFFIX = re.compile(r'^(?P<base>[^/]+/.+)-[0-9a-f]{4}$')
_CJK = re.compile(r'[⺀-鿿가-힯豈-﫿＀-￯\U00020000-\U0002ffff]')


def fingerprint_hash(fingerprint: str) -> str:
    return hashlib.sha256(fingerprint.encode('utf-8')).hexdigest()[:16]


def tokenizer_candidates(tokenizer_id: Optional[str], model: Optional[str]) -> List[str]:
    """Tokenizer ids to try: the requested one, then the served model name (platform suffix removed)."""
    out: List[str] = []
    for value in (tokenizer_id, model):
        value = (value or '').strip()
        if not value:
            continue
        m = _PLATFORM_SUFFIX.match(value)
        for candidate in ([m.group('base')] if m else []) + [value]:
            if '/' in candidate and candidate not in out:
                out.append(candidate)
    return out


def estimate_tokens(messages: List[Dict[str, Any]]) -> int:
    total = 3
    for message in messages:
        text = message_text(message)
        cjk = len(_CJK.findall(text))
        total += 4 + math.ceil(cjk / 1.4 + (len(text) - cjk) / 3.4)
    return total


# ---------------------------------------------------------------------------
# counters
# ---------------------------------------------------------------------------


class Counter:
    source = 'estimate'
    exact = False
    name = ESTIMATE_VERSION
    detail = 'characters per token by script'
    context_length: Optional[int] = None
    context_source: Optional[str] = None
    workers = 1

    @property
    def fingerprint(self) -> str:
        return ESTIMATE_VERSION

    def count(self, messages, tools) -> int:
        return estimate_tokens(messages)


class EndpointCounter(Counter):
    source = 'endpoint'
    exact = True
    workers = ENDPOINT_WORKERS

    def __init__(self, endpoint: Dict[str, Any], kwargs: Dict[str, Any]):
        import requests

        self.endpoint = endpoint
        self.kwargs = kwargs
        self.name = endpoint['model']
        self.url: Optional[str] = None
        self.session = requests.Session()
        self.session.headers.update(dict(endpoint.get('headers') or {}))
        if endpoint.get('api_key'):
            self.session.headers['Authorization'] = f"Bearer {endpoint['api_key']}"

    @property
    def fingerprint(self) -> str:
        return 'endpoint|' + json.dumps([self.endpoint['api_url'], self.endpoint['model'], self.kwargs], sort_keys=True)

    def urls(self) -> List[str]:
        base = self.endpoint['api_url'].rstrip('/')
        root = base[:-3] if base.endswith('/v1') else base
        return list(dict.fromkeys([root + '/tokenize', base + '/tokenize']))

    def _post(self, url, messages, tools, timeout):
        body = {'model': self.endpoint['model'], 'messages': messages, 'add_generation_prompt': True}
        if self.kwargs:
            body['chat_template_kwargs'] = self.kwargs
        if tools:
            body['tools'] = tools
        r = self.session.post(url, json=body, timeout=timeout)
        r.raise_for_status()
        data = r.json()
        if not isinstance(data, dict) or not isinstance(data.get('count'), int):
            raise ValueError('not a /tokenize answer')
        return data

    def probe(self, messages, tools) -> None:
        """Find the URL that answers; raises with the last reason when none does."""
        reasons = []
        for url in self.urls():
            try:
                data = self._post(url, messages, tools, PROBE_TIMEOUT)
            except Exception as exc:  # noqa: BLE001 - 404 from a gateway, connection errors, wrong shape
                reasons.append(f'{url}: {_short(exc)}')
                continue
            self.url = url
            self.detail = f'POST {url} (chat template of the served model)'
            if isinstance(data.get('max_model_len'), int):
                self.context_length, self.context_source = data['max_model_len'], 'endpoint'
            return
        raise RuntimeError('; '.join(reasons))

    def count(self, messages, tools) -> int:
        return self._post(self.url, messages, tools, ENDPOINT_TIMEOUT)['count']

    def models_context(self) -> None:
        """``max_model_len`` from ``GET /models`` (vLLM lists it per model)."""
        try:
            r = self.session.get(self.endpoint['api_url'].rstrip('/') + '/models', timeout=PROBE_TIMEOUT)
            r.raise_for_status()
            for item in r.json().get('data') or []:
                if item.get('id') == self.endpoint['model'] and isinstance(item.get('max_model_len'), int):
                    self.context_length, self.context_source = item['max_model_len'], 'endpoint'
        except Exception:  # noqa: BLE001 - the context length is optional
            pass


class LocalCounter(Counter):
    source = 'local'

    def __init__(self, tokenizer, name: str, path: str, kwargs: Dict[str, Any]):
        self.tokenizer = tokenizer
        self.name = name
        self.kwargs = kwargs
        self.templated = bool(getattr(tokenizer, 'chat_template', None))
        self.exact = self.templated
        self.detail = f'{name} (transformers, ' + ('chat template' if self.templated else 'no chat template') + ')'
        config = _read_json(os.path.join(path, 'config.json'))
        length = config.get('max_position_embeddings') if isinstance(config, dict) else None
        if isinstance(length, int) and length > 0:
            self.context_length, self.context_source = length, 'model_config'

    @property
    def fingerprint(self) -> str:
        return 'local|' + json.dumps([self.name, self.kwargs], sort_keys=True)

    def count(self, messages, tools) -> int:
        if not self.templated:
            return len(self.tokenizer.encode('\n'.join(message_text(m) for m in messages)))
        kwargs = dict(self.kwargs)
        if tools:
            kwargs['tools'] = tools
        result = self.tokenizer.apply_chat_template(messages, add_generation_prompt=True, tokenize=True, **kwargs)
        ids = result['input_ids'] if hasattr(result, 'keys') else result
        if ids and isinstance(ids[0], list):
            ids = ids[0]
        return len(ids)


def _short(exc: Exception) -> str:
    text = f'{type(exc).__name__}: {exc}'
    return text if len(text) <= 300 else text[:300] + '…'


def _read_json(path: str) -> Any:
    try:
        with open(path, encoding='utf-8') as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


def _download(tokenizer_id: str, cache_dir: str, allow_download: bool) -> str:
    """Local directory with the tokenizer files of *tokenizer_id* (ModelScope first, then Hugging Face)."""
    if os.path.isdir(tokenizer_id):
        return tokenizer_id
    reasons = []
    for hub in ('modelscope', 'huggingface'):
        for local_only in ((True, False) if allow_download else (True, )):
            try:
                if hub == 'modelscope':
                    from modelscope import snapshot_download

                    return snapshot_download(tokenizer_id, cache_dir=os.path.join(cache_dir, 'modelscope'),
                                             allow_patterns=TOKENIZER_PATTERNS, local_files_only=local_only)
                from huggingface_hub import snapshot_download as hf_download

                return hf_download(tokenizer_id, cache_dir=os.path.join(cache_dir, 'huggingface'),
                                   allow_patterns=TOKENIZER_PATTERNS, local_files_only=local_only)
            except Exception as exc:  # noqa: BLE001 - try the next hub
                if not local_only or not allow_download:
                    reasons.append(f'{hub}: {_short(exc)}')
    raise RuntimeError('; '.join(reasons) or 'not found')


def load_local(tokenizer_id: str, cache_dir: str, allow_download: bool, kwargs: Dict[str, Any]) -> LocalCounter:
    path = _download(tokenizer_id, cache_dir, allow_download)
    from transformers import AutoTokenizer

    tokenizer = AutoTokenizer.from_pretrained(path, trust_remote_code=False)
    return LocalCounter(tokenizer, tokenizer_id, path, kwargs)


def resolve(payload: Dict[str, Any], first: Optional[Dict[str, Any]]) -> Tuple[Counter, List[Dict[str, Any]]]:
    """The counter to use and every attempt (``{"source", "name", "ok", "reason"}``) on the way."""
    mode = payload.get('mode') or 'auto'
    kwargs = payload.get('chat_template_kwargs') or {}
    endpoint = payload.get('endpoint')
    attempts: List[Dict[str, Any]] = []
    messages = (first or {}).get('messages') or [{'role': 'user', 'content': 'hello'}]
    tools = (first or {}).get('tools')
    endpoint_counter = EndpointCounter(endpoint, kwargs) if endpoint else None

    if mode in ('auto', 'endpoint'):
        if endpoint_counter is None:
            attempts.append({'source': 'endpoint', 'name': None, 'ok': False,
                             'reason': payload.get('endpoint_error') or 'no model selected'})
        else:
            try:
                endpoint_counter.probe(messages, tools)
                attempts.append({'source': 'endpoint', 'name': endpoint_counter.url, 'ok': True, 'reason': None})
                if endpoint_counter.context_length is None:
                    endpoint_counter.models_context()
                return endpoint_counter, attempts
            except Exception as exc:  # noqa: BLE001
                attempts.append({'source': 'endpoint', 'name': endpoint['api_url'], 'ok': False, 'reason': _short(exc)})
        if mode == 'endpoint':
            raise LookupError(attempts)

    counter: Optional[Counter] = None
    if mode in ('auto', 'local'):
        candidates = payload.get('tokenizer_ids') or []
        if not candidates:
            attempts.append({'source': 'local', 'name': None, 'ok': False, 'reason': 'no tokenizer id'})
        for tokenizer_id in candidates:
            try:
                counter = load_local(tokenizer_id, payload['tokenizer_cache_dir'], bool(payload.get('allow_download')),
                                     kwargs)
                counter.count(messages, tools)
                attempts.append({'source': 'local', 'name': tokenizer_id, 'ok': True, 'reason': None})
                break
            except Exception as exc:  # noqa: BLE001
                counter = None
                attempts.append({'source': 'local', 'name': tokenizer_id, 'ok': False, 'reason': _short(exc)})
        if counter is None and mode == 'local':
            raise LookupError(attempts)
    if counter is None:
        counter = Counter()
        attempts.append({'source': 'estimate', 'name': ESTIMATE_VERSION, 'ok': True, 'reason': None})
    if endpoint_counter is not None:
        # what the server enforces wins over the model's config
        endpoint_counter.models_context()
        if endpoint_counter.context_length is not None:
            counter.context_length, counter.context_source = endpoint_counter.context_length, 'endpoint'
    return counter, attempts


# ---------------------------------------------------------------------------
# child job
# ---------------------------------------------------------------------------


def _count_unit(counter: Counter, unit_path: str, progress, done_before: int, total: int) -> Tuple[List[int], int]:
    samples = list(iter_samples(unit_path))
    counts: List[Optional[int]] = [None] * len(samples)
    estimated = 0

    def one(i: int) -> Tuple[int, int, bool]:
        s = samples[i]
        try:
            return i, int(counter.count(s['messages'], s.get('tools'))), False
        except Exception:  # noqa: BLE001 - this sample is estimated
            return i, estimate_tokens(s['messages']), True

    last = 0.0
    done = 0
    if counter.workers > 1:
        with ThreadPoolExecutor(max_workers=counter.workers) as pool:
            results = pool.map(one, range(len(samples)))
            for i, n, est in results:
                counts[i] = n
                estimated += est
                done += 1
                if time.monotonic() - last > 0.5:
                    last = time.monotonic()
                    progress.update(phase='tokenizing', done=done_before + done, total=total)
    else:
        for i in range(len(samples)):
            _, counts[i], est = one(i)
            estimated += est
            done += 1
            if time.monotonic() - last > 0.5:
                last = time.monotonic()
                progress.update(phase='tokenizing', done=done_before + done, total=total)
    return [int(c) for c in counts], estimated


def _first_sample(units: List[Dict[str, Any]]) -> Optional[Dict[str, Any]]:
    for unit in units:
        for sample in iter_samples(unit['path']):
            return sample
    return None


def run(payload: Dict[str, Any], progress) -> Dict[str, Any]:
    """Child entry: count every unit with the resolved source, then write the report document."""
    from ..store import atomic_write_json

    units = payload['units']
    progress.update(phase='resolving', done=0, total=sum(u['total'] for u in units))
    try:
        counter, attempts = resolve(payload, _first_sample(units))
    except LookupError as exc:
        return {'error': {'code': 'preview.tokenizer_unavailable', 'message': 'The requested tokenizer is not available',
                          'params': {'attempts': exc.args[0]}}}
    fp = counter.fingerprint
    fph = fingerprint_hash(fp)
    total = sum(u['total'] for u in units)
    done = 0
    estimated = 0
    for unit in units:
        path = counts_path(unit['path'], fph)
        existing = _read_json(path)
        if isinstance(existing, dict) and len(existing.get('counts') or []) == unit['total']:
            estimated += int(existing.get('estimated') or 0)
            done += unit['total']
            continue
        counts, est = _count_unit(counter, unit['path'], progress, done, total)
        atomic_write_json(path, {'fingerprint': fp, 'source': counter.source, 'counts': counts, 'estimated': est})
        estimated += est
        done += unit['total']
        progress.update(phase='tokenizing', done=done, total=total)
    report = dict(payload['report'])
    report['resolved'] = {'source': counter.source, 'name': counter.name, 'exact': counter.exact,
                          'detail': counter.detail, 'fingerprint': fp, 'fingerprint_hash': fph,
                          'attempts': attempts, 'estimated_samples': estimated,
                          'context_length': counter.context_length, 'context_source': counter.context_source}
    report['created_at'] = time.strftime('%Y-%m-%dT%H:%M:%S%z')
    atomic_write_json(payload['report_path'], report)
    return {'source': counter.source, 'estimated': estimated}
