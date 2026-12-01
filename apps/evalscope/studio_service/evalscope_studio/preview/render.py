"""Child side of a render job: let EvalScope build the requests an evaluation would send.

For every unit the child does what ``Evaluator.eval`` does before predicting (``evaluator.py``:
``self.benchmark.load_dataset()``, empty subsets dropped) and what ``OpenAICompatibleAPI.generate``
does to the input (``openai_chat_messages(sample.input, reasoning_format=...)`` and
``openai_chat_tools``), so the stored messages are the request body's ``messages``. Prompt templates,
few-shot examples, system prompts, choice formatting, ``limit``, ``shuffle`` and the seed all come from
EvalScope itself; custom benchmarks are registered from a snapshot first, as in the evaluation child.

payload::

    {"task_config": {...}, "snapshot_dir": str | None, "plugin_loader": "module:function" | None,
     "units": [{"key": "...", "dataset": "gsm8k", "path": "<cache>/units/<key>"}]}
"""

import json
import os
import shutil
import time
from typing import Any, Dict, List, Optional, Tuple

from .cache import SCHEMA

#: data URIs (images, audio) are replaced by a short marker in the stored copy
MEDIA_PREVIEW_CHARS = 64


def _strip_media(value: Any) -> Tuple[Any, bool]:
    """Replace inline media (``data:`` URIs) by a marker; returns ``(value, had_media)``."""
    if isinstance(value, str):
        if value.startswith('data:') and len(value) > MEDIA_PREVIEW_CHARS:
            return f'{value[:MEDIA_PREVIEW_CHARS]}… ({len(value)} chars)', True
        return value, False
    if isinstance(value, list):
        out, media = [], False
        for item in value:
            v, m = _strip_media(item)
            out.append(v)
            media = media or m
        return out, media
    if isinstance(value, dict):
        out, media = {}, False
        for k, item in value.items():
            v, m = _strip_media(item)
            out[k] = v
            media = media or m or k in ('image_url', 'input_audio', 'video_url')
        return out, media
    return value, False


def message_text(message: Dict[str, Any]) -> str:
    """The text of one OpenAI message (string content or the text parts of a list)."""
    content = message.get('content')
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return ''.join(p.get('text', '') for p in content if isinstance(p, dict) and isinstance(p.get('text'), str))
    return ''


def char_count(messages: List[Dict[str, Any]]) -> int:
    return sum(len(message_text(m)) for m in messages)


def _id(value: Any) -> Optional[str]:
    return None if value is None else str(value)


def _target(value: Any) -> Any:
    if value is None or isinstance(value, str):
        return value
    if isinstance(value, (list, tuple)):
        return [v if isinstance(v, str) else json.dumps(v, ensure_ascii=False, default=str) for v in value]
    return json.dumps(value, ensure_ascii=False, default=str)


def inexact_reason(adapter, task_config) -> Optional[str]:
    """Why the stored input may differ from what is sent (None when it is the exact request)."""
    from evalscope.api.benchmark.adapters.default_data_adapter import DefaultDataAdapter

    if getattr(task_config, 'agent_config', None) is not None:
        return 'agent_loop'
    cls = type(adapter)
    for name in ('_on_inference', 'run_inference', '_on_inference_start'):
        if getattr(cls, name, None) is not getattr(DefaultDataAdapter, name, None):
            return 'custom_inference'
    return None


def _count_subset_loads(adapter, progress) -> int:
    """Report "split i of n loaded" while EvalScope loads (and maybe downloads) a dataset; returns n.

    ``load_subsets`` calls ``self.load_subset`` once per subset, and ``self.load_fewshot_subset`` once more
    per subset when few-shot examples come from a train split; wrapping them on this instance only adds a
    progress update after each call (the loaded data is untouched)."""
    subsets = len(getattr(adapter, 'subset_list', None) or []) or 1
    try:
        fewshot = bool(adapter._should_load_fewshot())
    except Exception:  # noqa: BLE001 - adapters without the hook: count test splits only
        fewshot = False
    total = subsets * (2 if fewshot else 1)
    loaded = [0]

    def wrap(name):
        original = getattr(adapter, name)

        def load(*args, **kwargs):
            result = original(*args, **kwargs)
            loaded[0] += 1
            progress.update(phase='loading', done=min(loaded[0], total), total=total)
            return result

        setattr(adapter, name, load)

    wrap('load_subset')
    if fewshot:
        wrap('load_fewshot_subset')
    return total


def render_unit(adapter, unit: Dict[str, Any], task_config, progress, position: Tuple[int, int]) -> Dict[str, Any]:
    from evalscope.models.utils.openai import openai_chat_messages, openai_chat_tools

    reasoning = getattr(task_config.generation_config, 'reasoning_history', None) or 'reasoning_field'
    reason = inexact_reason(adapter, task_config)
    progress.update(phase='loading', unit=unit['key'], dataset=unit['dataset'], unit_index=position[0],
                    units=position[1], done=0, total=0)
    progress.update(total=_count_subset_loads(adapter, progress))
    datasets = {k: v for k, v in adapter.load_dataset().items() if len(v) > 0}
    total = sum(len(v) for v in datasets.values())
    final = unit['path']
    tmp = f'{final}.tmp-{os.getpid()}'
    shutil.rmtree(tmp, ignore_errors=True)
    os.makedirs(tmp)
    offsets: List[int] = []
    chars: List[int] = []
    subsets = []
    media = False
    done = 0
    last = 0.0
    with open(os.path.join(tmp, 'samples.jsonl'), 'wb') as f:
        for subset, dataset in datasets.items():
            start = len(offsets)
            for i, sample in enumerate(dataset):
                messages = openai_chat_messages(sample.input, reasoning_format=reasoning)
                tools = openai_chat_tools(sample.tools) if sample.tools else None
                messages, m1 = _strip_media([dict(m) for m in messages])
                tools, m2 = _strip_media(tools)
                media = media or m1 or m2
                row = {'subset': subset, 'index': i, 'id': _id(sample.id), 'messages': messages,
                       'tools': tools, 'target': _target(sample.target),
                       'choices': [str(c) for c in sample.choices] if sample.choices else None,
                       'chars': char_count(messages)}
                offsets.append(f.tell())
                chars.append(row['chars'])
                f.write((json.dumps(row, ensure_ascii=False) + '\n').encode('utf-8'))
                done += 1
                now = time.monotonic()
                if now - last > 0.5:
                    last = now
                    progress.update(phase='rendering', done=done, total=total)
            subsets.append({'name': subset, 'start': start, 'count': len(offsets) - start})
    if media and reason is None:
        reason = 'media'
    from evalscope.version import __version__

    index = {'schema': SCHEMA, 'key': unit['key'], 'dataset': unit['dataset'], 'total': len(offsets),
             'subsets': subsets, 'offsets': offsets, 'chars': chars, 'exact': reason is None,
             'inexact_reason': reason, 'evalscope_version': __version__,
             'created_at': time.strftime('%Y-%m-%dT%H:%M:%S%z')}
    with open(os.path.join(tmp, 'index.json'), 'w', encoding='utf-8') as f:
        json.dump(index, f, ensure_ascii=False)
    shutil.rmtree(final, ignore_errors=True)
    os.replace(tmp, final)
    progress.update(phase='rendering', done=total, total=total)
    return {'key': unit['key'], 'total': len(offsets)}


def run(payload: Dict[str, Any], progress) -> Dict[str, Any]:
    """Child entry (``jobs`` calls it in a spawn process)."""
    from ..hooks import load_child_plugins
    from ..runner.worker import SECRET_ENV

    for name in SECRET_ENV:
        os.environ.pop(name, None)
    load_child_plugins(payload.get('plugin_loader'), payload.get('snapshot_dir'))
    from evalscope.api.registry import get_benchmark
    from evalscope.config import TaskConfig

    config = TaskConfig.from_dict(payload['task_config'])
    rendered = []
    errors = []
    units = payload['units']
    for n, unit in enumerate(units):
        try:
            adapter = get_benchmark(unit['dataset'], config)
            rendered.append(render_unit(adapter, unit, config, progress, (n, len(units))))
        except Exception as exc:  # noqa: BLE001 - one broken dataset must not hide the others
            errors.append({'key': unit['key'], 'dataset': unit['dataset'],
                           'message': f'{type(exc).__name__}: {exc}'[:2000]})
    return {'rendered': rendered, 'errors': errors}
