"""Answer extractors: ordered EvalScope filter lists, built-in presets plus library objects (api.md §10.1)."""

from collections import OrderedDict
from typing import Any, Dict, List, Optional, Union

from pydantic import BaseModel, ConfigDict, Field

from .. import _compat as core
from .catalog import FILTER_NAMES

THINK = {'name': 'remove_until', 'args': {'delimiter': '</think>'}}
MAX_TEST_OUTPUTS = 50


def _d(zh: str, en: str) -> Dict[str, str]:
    return {'zh': zh, 'en': en}


BUILTIN: List[Dict[str, Any]] = [
    {'id': 'builtin:answer-letter', 'name': _d('选项字母', 'Option letter'),
     'description': _d('从“ANSWER: X”“答案：X”或末尾单个字母中取选项', 'Letter after ANSWER:/答案：, or a trailing letter'),
     'filters': [THINK, {'name': 'regex', 'args': {
         'regex_pattern': r'(?m)(?:ANSWER|答案)\s*[:：]\s*\(?([A-J])(?![A-Za-z])|^\s*\(?([A-J])\)?[.。]?\s*$',
         'group_select': -1, 'fallback': ''}}]},
    {'id': 'builtin:last-number', 'name': _d('最后一个数', 'Last number'),
     'description': _d('取输出里最后一个数，去掉千分位', 'The last number in the output, without thousands separators'),
     'filters': [THINK,
                 {'name': 'regex', 'args': {'regex_pattern': r'[-+]?\d[\d,]*(?:\.\d+)?', 'group_select': -1,
                                            'fallback': ''}},
                 {'name': 'studio_normalize_number', 'args': {}}]},
    {'id': 'builtin:boxed', 'name': _d('\\boxed{} 内容', '\\boxed{} content'),
     'description': _d('取最后一个 \\boxed{…} 里的内容', 'Content of the last \\boxed{…}'),
     'filters': [THINK,
                 {'name': 'regex', 'args': {'regex_pattern': r'\\boxed\{((?:[^{}]|\{[^{}]*\})*)\}',
                                            'group_select': -1, 'fallback': '[invalid]'}}]},
    {'id': 'builtin:answer-is', 'name': _d('“答案是”之后', 'After "answer is"'),
     'description': _d('取“answer is: …”“答案是：…”之后到行尾的内容', 'Text after "answer is:" / "答案是：" up to the line end'),
     'filters': [THINK, {'name': 'regex', 'args': {
         'regex_pattern': r'(?im)(?:answer is|答案是|答案为)\s*[:：]?\s*(.+?)\s*$', 'group_select': -1,
         'fallback': '[invalid]'}}]},
    {'id': 'builtin:last-line', 'name': _d('最后一行', 'Last line'),
     'description': _d('取最后一个非空行', 'The last non-empty line'),
     'filters': [THINK,
                 {'name': 'regex', 'args': {'regex_pattern': r'(?m)^\s*(\S.*?)\s*$', 'group_select': -1,
                                            'fallback': ''}}]},
    {'id': 'builtin:strip-thinking', 'name': _d('去掉思考过程', 'Strip thinking'),
     'description': _d('只去掉 </think> 及之前的内容', 'Only drop everything up to </think>'),
     'filters': [THINK]},
]
BUILTIN_BY_ID = {item['id']: item for item in BUILTIN}

_collection = core.JsonCollection('extractors', 'extractor')


class FilterStep(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str
    args: Dict[str, Any] = Field(default_factory=dict)


class ExtractorBody(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: Union[str, Dict[str, str]]
    description: Union[str, Dict[str, str]] = ''
    filters: List[FilterStep] = Field(min_length=1)


class ExtractorUpdate(ExtractorBody):
    revision: int


class ExtractorTest(BaseModel):
    model_config = ConfigDict(extra='forbid')
    filters: List[FilterStep] = Field(min_length=1)
    outputs: List[str] = Field(min_length=1, max_length=MAX_TEST_OUTPUTS)


def _i18n(value: Union[str, Dict[str, str]]) -> Dict[str, str]:
    if isinstance(value, str):
        return {'zh': value, 'en': value}
    return {'zh': value.get('zh', ''), 'en': value.get('en', '')}


def _builtin_api(item: Dict[str, Any]) -> Dict[str, Any]:
    return {'id': item['id'], 'builtin': True, 'name': item['name'], 'description': item['description'],
            'filters': item['filters'], 'revision': 1}


def check_filters(filters: List[FilterStep]) -> List[Dict[str, Any]]:
    seen = set()
    out = []
    for i, step in enumerate(filters):
        if step.name not in FILTER_NAMES:
            raise core.StudioError(400, 'extractor.unknown_filter', f'Unknown filter {step.name}',
                                   {'name': step.name}, [core.detail(f'filters.{i}.name', 'unknown filter')])
        if step.name in seen:
            raise core.StudioError(400, 'extractor.duplicate_filter', f'Filter {step.name} appears twice',
                                   {'name': step.name}, [core.detail(f'filters.{i}.name', 'duplicate')])
        seen.add(step.name)
        out.append({'name': step.name, 'args': step.args})
    return out


def list_extractors() -> List[Dict[str, Any]]:
    return [_builtin_api(b) for b in BUILTIN] + [dict(e, builtin=False) for e in _collection.list()]


def get(ident: str) -> Dict[str, Any]:
    if ident in BUILTIN_BY_ID:
        return _builtin_api(BUILTIN_BY_ID[ident])
    if ident.startswith('builtin:'):
        raise core.not_found('extractor', ident)
    return dict(_collection.get(ident), builtin=False)


def exists(ident: str) -> bool:
    try:
        get(ident)
        return True
    except core.StudioError:
        return False


def create(body: ExtractorBody) -> Dict[str, Any]:
    value = {'id': core.new_id('ex_'), 'name': _i18n(body.name), 'description': _i18n(body.description),
             'filters': check_filters(body.filters)}
    return dict(_collection.create(value), builtin=False)


def update(ident: str, body: ExtractorUpdate) -> Dict[str, Any]:
    if ident.startswith('builtin:'):
        get(ident)
        raise core.builtin_readonly('extractor', ident)
    changes = {'name': _i18n(body.name), 'description': _i18n(body.description), 'filters': check_filters(body.filters)}
    return dict(_collection.update(ident, changes, body.revision), builtin=False)


def delete(ident: str) -> None:
    if ident.startswith('builtin:'):
        get(ident)
        raise core.builtin_readonly('extractor', ident)
    _collection.get(ident)
    used = core.references_to('extractor', ident) + _benchmarks_using(ident)
    if used:
        raise core.in_use('extractor', ident, used)
    _collection.delete(ident)


def _benchmarks_using(ident: str) -> List[str]:
    from ..benchmarks import store
    return [f'custom:{b["name"]}' for b in store.list_benchmarks() if b['scoring'].get('extractor_id') == ident]


def to_filters_dict(filters: List[Dict[str, Any]]) -> 'OrderedDict[str, Any]':
    """Ordered list -> the ``filters`` dict of ``dataset_args`` / ``BenchmarkMeta``."""
    return OrderedDict((f['name'], dict(f.get('args') or {})) for f in filters)


def filters_for(ident: Optional[str]) -> Optional['OrderedDict[str, Any]']:
    if not ident:
        return None
    return to_filters_dict(get(ident)['filters'])


def test_extractor(body: ExtractorTest) -> Dict[str, Any]:
    from evalscope.api.filter import build_filter_ensemble
    import evalscope.filters  # noqa: F401 -- registers the built-in filters
    from ..plugins.filters import register_studio_filters
    register_studio_filters()
    filters = check_filters(body.filters)
    try:
        ensemble = build_filter_ensemble('studio-test', to_filters_dict(filters))
    except Exception as exc:  # noqa: BLE001 -- bad filter args are reported per row
        message = f'{type(exc).__name__}: {exc}'
        return {'results': [{'input': text, 'output': None, 'error': message} for text in body.outputs]}
    results = []
    for text in body.outputs:
        try:
            results.append({'input': text, 'output': ensemble(text), 'error': None})
        except Exception as exc:  # noqa: BLE001
            results.append({'input': text, 'output': None, 'error': f'{type(exc).__name__}: {exc}'})
    return {'results': results}
