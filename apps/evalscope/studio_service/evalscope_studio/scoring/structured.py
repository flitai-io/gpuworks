"""Structured (JSON) output: settings, lenient parsing, schemas and the JSON scorers (api.md §13).

Pure Python (no Flask, no EvalScope): the evaluation child (``plugins.structured``), the try-out route
(``POST /structured/test``) and the results summary all use these functions, so a try-out scores a row
exactly like a run does.

Every scored row gets a ``StructuredCheck`` dict (stored in ``score.metadata["structured"]``)::

    {"kind": "json", "mode": "constrained" | "prompt_fallback" | "prompt", "fallback_reason": str | None,
     "parsed": <value> | None, "parse_error": str | None, "parse_how": "direct" | "fenced" | "embedded" | None,
     "answer": <value at answer_path> | None, "expected": <value> | None,
     "ok": bool | None, "category": <first error category> | None, "errors": [ErrorItem, ...]}

``ErrorItem`` = ``{"category", "path", "message", "expected", "actual"}``; categories are listed in
:data:`ERROR_CATEGORIES` (shared with the tool-call matcher in :mod:`.tool_match`).
"""

import json
import math
import re
from typing import Any, Dict, List, Literal, Optional, Tuple

from pydantic import BaseModel, ConfigDict, Field, model_validator

LETTERS = 'ABCDEFGHIJ'
MAX_TEST_ROWS = 50
SCHEMA_NAME = 'studio_answer'


def _d(zh: str, en: str) -> Dict[str, str]:
    return {'zh': zh, 'en': en}


# Error categories of structured and tool-call scoring (GET /catalog/structured-scorers).
ERROR_CATEGORIES: Dict[str, Dict[str, str]] = {
    'invalid_json': _d('不是合法 JSON', 'Not valid JSON'),
    'schema_mismatch': _d('不符合 JSON Schema', 'Does not match the JSON Schema'),
    'missing_field': _d('缺少字段', 'Missing field'),
    'field_mismatch': _d('字段值不符', 'Field value differs'),
    'wrong_answer': _d('答案错误', 'Wrong answer'),
    'missing_call': _d('应调用工具却未调用', 'Expected a tool call, got none'),
    'unexpected_call': _d('不应调用却调用了工具', 'Called a tool when it should not'),
    'wrong_function': _d('函数名错误', 'Wrong function'),
    'wrong_arguments': _d('参数错误', 'Wrong arguments'),
    'invalid_arguments': _d('参数不是合法 JSON', 'Arguments are not valid JSON'),
    'schema_violation': _d('参数不符合工具定义', 'Arguments violate the tool schema'),
    'call_count': _d('调用次数不符', 'Wrong number of calls'),
    'order_mismatch': _d('调用顺序不符', 'Calls in the wrong order'),
    'request_error': _d('请求失败（未计分）', 'Request failed (not scored)'),
}

SCORER_TYPES: List[Dict[str, Any]] = [
    {'type': 'json_valid', 'kind': 'json', 'name': _d('JSON 合法性', 'Valid JSON'),
     'description': _d('输出（宽松解析：去掉代码块、截取第一个 JSON 对象）能解析为 JSON 对象或数组记 1',
                       '1 when the output parses as a JSON object or array (lenient: code fences stripped, '
                       'first JSON object taken)')},
    {'type': 'json_schema', 'kind': 'json', 'name': _d('JSON Schema 校验', 'JSON Schema validation'),
     'description': _d('解析后符合 JSON Schema（默认用输出约束的 schema）记 1，逐条列出不符之处',
                       '1 when the parsed output validates against the JSON Schema (the output schema by default); '
                       'each violation is listed')},
    {'type': 'fields', 'kind': 'json', 'name': _d('字段级比较', 'Field comparison'),
     'description': _d('按字段路径逐个比较：精确、数值容差、集合/子集/超集、正则；全部通过记 1，部分得分记入 normalized_score',
                       'Compare fields by path: exact, numeric tolerance, set/subset/superset, regex; 1 when all '
                       'pass, the passing share goes to normalized_score')},
    {'type': 'tool_call', 'kind': 'tool_call', 'name': _d('工具调用匹配', 'Tool-call match'),
     'description': _d('函数名精确匹配，参数逐字段比较（类型宽松/严格、忽略字段、数值容差、字符串规范化），可要求调用顺序；'
                       '期望“不应调用”时调用了工具记 0',
                       'Function names must match; arguments are compared field by field (loose or strict types, '
                       'ignored fields, numeric tolerance, string normalisation), optionally in order; calling a '
                       'tool when none is expected scores 0')},
]


# ---------------------------------------------------------------------------------- settings


class _Strict(BaseModel):
    model_config = ConfigDict(extra='forbid')


Normalize = Literal['none', 'trim', 'trim_lower']


class FieldCheck(_Strict):
    """One field comparison of the ``fields`` scorer."""

    path: str = Field(min_length=1, description='Path in the parsed output: a.b, items[0].name')
    compare: Literal['exact', 'number', 'set', 'subset', 'superset', 'regex'] = 'exact'
    #: literal expected value (a pattern for ``regex``); null = take it from the reference
    expected: Any = None
    #: path in the reference JSON (default: the same ``path``); a non-JSON reference is the value itself
    expected_path: Optional[str] = None
    tolerance: float = Field(default=0.0, ge=0)
    normalize: Normalize = 'trim'


class JsonScorer(_Strict):
    type: Literal['json_valid', 'json_schema', 'fields']
    #: ``json_schema`` scorer: the schema to validate against (null = the output schema)
    json_schema: Optional[Dict[str, Any]] = None
    fields: List[FieldCheck] = Field(default_factory=list)

    @model_validator(mode='after')
    def _fields(self):
        if self.type == 'fields' and not self.fields:
            raise ValueError('the fields scorer needs at least one field check')
        return self


class StructuredOutput(_Strict):
    """JSON output settings of a qa/mcq benchmark (custom benchmark ``scoring.structured`` or a task's
    ``scoring.per_benchmark[ref].structured``)."""

    enabled: bool = True
    #: json_schema: constrain decoding with ``response_format`` (falls back to json_prompt when the engine
    #: rejects it and ``fallback`` is on); json_prompt: only ask for JSON in the prompt and parse leniently
    mode: Literal['json_schema', 'json_prompt'] = 'json_schema'
    #: auto: {"reasoning": string, "answer": enum(option letters) | string}; custom: ``json_schema``
    schema_source: Literal['auto', 'custom'] = 'auto'
    json_schema: Optional[Dict[str, Any]] = None
    #: field holding the answer the benchmark's metrics (or Python scorer) compare with the reference
    answer_path: str = Field(default='answer', min_length=1)
    fallback: bool = True
    #: a JSON scorer replaces the benchmark's metrics (reported as accuracy)
    scorer: Optional[JsonScorer] = None

    @model_validator(mode='after')
    def _schema(self):
        if self.schema_source == 'custom':
            if not isinstance(self.json_schema, dict) or not self.json_schema:
                raise ValueError('schema_source=custom needs json_schema')
            problems = schema_problems(self.json_schema)
            if problems:
                raise ValueError(f'json_schema is not a valid JSON Schema: {problems[0]}')
        if self.scorer is not None and self.scorer.json_schema is not None:
            problems = schema_problems(self.scorer.json_schema)
            if problems:
                raise ValueError(f'scorer.json_schema is not a valid JSON Schema: {problems[0]}')
        return self


def parse_settings(value: Any) -> Optional[StructuredOutput]:
    if value is None:
        return None
    return value if isinstance(value, StructuredOutput) else StructuredOutput.model_validate(value)


# ---------------------------------------------------------------------------------- schemas


def schema_problems(schema: Any) -> List[str]:
    """Why ``schema`` is not a usable JSON Schema (empty = fine)."""
    if not isinstance(schema, dict):
        return ['the schema must be a JSON object']
    try:
        from jsonschema import Draft202012Validator
        from jsonschema.exceptions import SchemaError
    except ImportError:  # pragma: no cover -- jsonschema ships with EvalScope
        return []
    try:
        Draft202012Validator.check_schema(schema)
    except SchemaError as exc:
        return [exc.message]
    return []


def auto_schema(kind: str, choices: Optional[List[Any]] = None) -> Dict[str, Any]:
    """``{"reasoning": string, "answer": ...}``; multiple choice answers are an enum of the option letters."""
    answer: Dict[str, Any] = {'type': 'string'}
    if kind == 'mcq':
        count = len(choices or []) or len(LETTERS)
        answer = {'type': 'string', 'enum': list(LETTERS[:min(count, len(LETTERS))])}
    return {'type': 'object', 'properties': {'reasoning': {'type': 'string'}, 'answer': answer},
            'required': ['reasoning', 'answer'], 'additionalProperties': False}


def output_schema(settings: StructuredOutput, kind: str, choices: Optional[List[Any]] = None) -> Dict[str, Any]:
    if settings.schema_source == 'custom' and settings.json_schema:
        return settings.json_schema
    return auto_schema(kind, choices)


def response_format(schema: Dict[str, Any], strict: bool = True) -> Dict[str, Any]:
    """The OpenAI ``response_format`` (sent through ``generation_config.extra_body``). ``strict`` is only
    claimed for the auto schema: OpenAI rejects strict schemas without ``additionalProperties: false``."""
    body: Dict[str, Any] = {'name': SCHEMA_NAME, 'schema': schema}
    if strict:
        body['strict'] = True
    return {'type': 'json_schema', 'json_schema': body}


def instruction(schema: Dict[str, Any], kind: str, answer_path: str) -> str:
    """Prompt text asking for the JSON reply (sent in both modes: it also guides constrained decoding)."""
    lines = ['Reply with a single JSON object and nothing else (no code fences), matching this JSON Schema:',
             json.dumps(schema, ensure_ascii=False)]
    props = schema.get('properties') if isinstance(schema, dict) else None
    if isinstance(props, dict) and 'reasoning' in props:
        lines.append('Think step by step in "reasoning" first, then give the final answer in '
                     f'"{answer_path}".')
    if kind == 'mcq':
        lines.append(f'"{answer_path}" must be the letter of the chosen option.')
    lines.append('This replaces any earlier instruction about the answer format.')
    return '\n'.join(lines)


def validate(schema: Dict[str, Any], value: Any) -> List[Dict[str, Any]]:
    """JSON Schema violations as ErrorItems (``schema_mismatch``)."""
    try:
        from jsonschema import Draft202012Validator
    except ImportError:  # pragma: no cover
        return []
    out = []
    for err in sorted(Draft202012Validator(schema).iter_errors(value), key=lambda e: list(e.absolute_path)):
        out.append(error_item('schema_mismatch', format_path(list(err.absolute_path)), err.message, None,
                              _short(err.instance)))
        if len(out) >= 20:
            break
    return out


# ---------------------------------------------------------------------------------- parsing

_THINK_RE = re.compile(r'<think>.*?</think>', re.S)
_FENCE_RE = re.compile(r'```(?:json|JSON)?\s*\n?(.*?)```', re.S)


def strip_thinking(text: str) -> str:
    text = _THINK_RE.sub('', text or '')
    if '</think>' in text:  # an opening tag the template already sent
        text = text.rsplit('</think>', 1)[1]
    return text.strip()


def parse_lenient(text: Any) -> Dict[str, Any]:
    """``{"ok", "value", "error", "how"}``: the whole text, a fenced block, else the first JSON object
    or array embedded in the text. ``<think>`` blocks are dropped first."""
    if not isinstance(text, str):
        if isinstance(text, (dict, list)):
            return {'ok': True, 'value': text, 'error': None, 'how': 'direct'}
        text = '' if text is None else str(text)
    body = strip_thinking(text)
    if not body:
        return {'ok': False, 'value': None, 'error': 'empty output', 'how': None}
    try:
        value = json.loads(body)
        if isinstance(value, (dict, list)):
            return {'ok': True, 'value': value, 'error': None, 'how': 'direct'}
    except ValueError as exc:
        first_error = f'{exc}'
    else:
        first_error = f'the output is a JSON {type(value).__name__}, not an object or array'
    for block in _FENCE_RE.findall(body):
        try:
            value = json.loads(block.strip())
        except ValueError:
            continue
        if isinstance(value, (dict, list)):
            return {'ok': True, 'value': value, 'error': None, 'how': 'fenced'}
    decoder = json.JSONDecoder()
    for match in re.finditer(r'[{\[]', body):
        try:
            value, _ = decoder.raw_decode(body, match.start())
        except ValueError:
            continue
        if isinstance(value, dict) or (isinstance(value, list) and match.group() == '['):
            return {'ok': True, 'value': value, 'error': None, 'how': 'embedded'}
    return {'ok': False, 'value': None, 'error': first_error, 'how': None}


# ---------------------------------------------------------------------------------- paths

_TOKEN_RE = re.compile(r'([^.\[\]]+)|\[(\d+)\]')


def split_path(path: str) -> List[Any]:
    path = (path or '').strip()
    if path in ('', '$', '.'):
        return []
    if path.startswith('$.'):
        path = path[2:]
    return [int(m.group(2)) if m.group(2) is not None else m.group(1) for m in _TOKEN_RE.finditer(path)]


def format_path(parts: List[Any]) -> str:
    out = ''
    for part in parts:
        out += f'[{part}]' if isinstance(part, int) else (f'.{part}' if out else str(part))
    return out or '$'


def get_path(value: Any, path: str) -> Tuple[bool, Any]:
    for part in split_path(path):
        if isinstance(part, int) and isinstance(value, list) and -len(value) <= part < len(value):
            value = value[part]
        elif isinstance(part, str) and isinstance(value, dict) and part in value:
            value = value[part]
        else:
            return False, None
    return True, value


# ---------------------------------------------------------------------------------- comparisons


def error_item(category: str, path: Optional[str], message: str, expected: Any = None,
               actual: Any = None) -> Dict[str, Any]:
    return {'category': category, 'path': path, 'message': message, 'expected': expected, 'actual': actual}


def _short(value: Any, limit: int = 300) -> Any:
    text = json.dumps(value, ensure_ascii=False, default=str)
    return value if len(text) <= limit else text[:limit] + '…'


def normalize_text(value: str, mode: str) -> str:
    if mode == 'none':
        return value
    value = ' '.join(value.split())
    return value.lower() if mode == 'trim_lower' else value


def as_number(value: Any) -> Optional[float]:
    if isinstance(value, bool):
        return None
    if isinstance(value, (int, float)):
        return float(value) if math.isfinite(float(value)) else None
    if isinstance(value, str):
        text = value.strip().replace(',', '')
        try:
            number = float(text)
        except ValueError:
            return None
        return number if math.isfinite(number) else None
    return None


def _norm_item(value: Any, mode: str) -> Any:
    if isinstance(value, str):
        return normalize_text(value, mode)
    return json.dumps(value, sort_keys=True, ensure_ascii=False)


def _as_list(value: Any) -> Optional[List[Any]]:
    if isinstance(value, list):
        return value
    if isinstance(value, str):
        parsed = parse_lenient(value)
        if parsed['ok'] and isinstance(parsed['value'], list):
            return parsed['value']
        return [part for part in (p.strip() for p in value.split(',')) if part]
    return None


def compare_field(check: FieldCheck, actual: Any, expected: Any) -> Tuple[bool, str]:
    """``(ok, message)`` for one field."""
    mode = check.normalize
    if check.compare == 'number':
        a, e = as_number(actual), as_number(expected)
        if a is None or e is None:
            return False, f'not a number: {_short(actual if a is None else expected)!r}'
        ok = abs(a - e) <= check.tolerance + 1e-12
        return ok, '' if ok else f'{a:g} differs from {e:g} by more than {check.tolerance:g}'
    if check.compare == 'regex':
        try:
            pattern = re.compile(str(expected), re.I if mode == 'trim_lower' else 0)
        except re.error as exc:
            return False, f'bad pattern: {exc}'
        text = actual if isinstance(actual, str) else json.dumps(actual, ensure_ascii=False)
        ok = pattern.search(text.strip() if mode != 'none' else text) is not None
        return ok, '' if ok else f'does not match /{expected}/'
    if check.compare in ('set', 'subset', 'superset'):
        a_list, e_list = _as_list(actual), _as_list(expected)
        if a_list is None or e_list is None:
            return False, 'not a list'
        a_set = {_norm_item(v, mode) for v in a_list}
        e_set = {_norm_item(v, mode) for v in e_list}
        if check.compare == 'set':
            ok = a_set == e_set
        elif check.compare == 'subset':
            ok = a_set <= e_set
        else:
            ok = a_set >= e_set
        if ok:
            return True, ''
        missing, extra = sorted(e_set - a_set), sorted(a_set - e_set)
        parts = ([f'missing {missing}'] if missing and check.compare != 'subset' else []) + (
            [f'unexpected {extra}'] if extra and check.compare != 'superset' else [])
        return False, '; '.join(parts) or 'sets differ'
    if isinstance(actual, str) and isinstance(expected, str):
        ok = normalize_text(actual, mode) == normalize_text(expected, mode)
    elif isinstance(expected, str) and not isinstance(actual, (dict, list)) and actual is not None:
        ok = normalize_text(str(actual) if not isinstance(actual, bool) else str(actual).lower(), mode) == \
            normalize_text(expected, mode)
    else:
        ok = actual == expected
    return ok, '' if ok else 'values differ'


def reference_value(reference: Any) -> Tuple[bool, Any]:
    """``(is_json, value)``: a JSON object/array reference is parsed, anything else stays as it is."""
    if isinstance(reference, (dict, list)):
        return True, reference
    if isinstance(reference, str) and reference.strip()[:1] in ('{', '['):
        parsed = parse_lenient(reference)
        if parsed['ok']:
            return True, parsed['value']
    return False, reference


def check_fields(fields: List[FieldCheck], parsed: Any, reference: Any) -> Tuple[List[Dict[str, Any]], int]:
    """``(errors, passed)`` over the field checks."""
    is_json, ref = reference_value(reference)
    errors, passed = [], 0
    for check in fields:
        found, actual = get_path(parsed, check.path)
        if check.expected is not None:
            expected, have_expected = check.expected, True
        elif is_json:
            have_expected, expected = get_path(ref, check.expected_path or check.path)
        else:
            have_expected, expected = ref is not None, ref
        if not have_expected:
            errors.append(error_item('missing_field', check.path, 'the reference has no value for this path'))
            continue
        if not found:
            errors.append(error_item('missing_field', check.path, 'not in the output', _short(expected)))
            continue
        ok, message = compare_field(check, actual, expected)
        if ok:
            passed += 1
        else:
            errors.append(error_item('field_mismatch', check.path, message, _short(expected), _short(actual)))
    return errors, passed


# ---------------------------------------------------------------------------------- scoring one row


def answer_text(value: Any, kind: str) -> str:
    """The extracted answer the benchmark's metrics see."""
    if value is None:
        return ''
    if isinstance(value, str):
        text = value.strip()
        if kind == 'mcq':
            match = re.fullmatch(r'\(?([A-Ja-j])[).:]?(?:\s.*)?', text, re.S)
            return match.group(1).upper() if match else text
        return text
    if isinstance(value, bool):
        return 'true' if value else 'false'
    if isinstance(value, (int, float)):
        return f'{value:g}' if isinstance(value, float) else str(value)
    return json.dumps(value, ensure_ascii=False)


def evaluate(settings: StructuredOutput, kind: str, output: str, reference: Any = None,
             choices: Optional[List[Any]] = None, mode: str = 'prompt',
             fallback_reason: Optional[str] = None) -> Dict[str, Any]:
    """Parse and check one output; the StructuredCheck dict (module doc).

    ``ok``/``value`` reflect the JSON scorer when one is configured; without one ``ok`` is None (the
    benchmark's metrics decide) and only parsing/schema problems are listed.
    """
    parsed = parse_lenient(output)
    check: Dict[str, Any] = {'kind': 'json', 'mode': mode, 'fallback_reason': fallback_reason,
                             'parsed': parsed['value'], 'parse_error': parsed['error'], 'parse_how': parsed['how'],
                             'answer': None, 'expected': None, 'ok': None, 'category': None, 'errors': [],
                             'value': None, 'partial': None}
    if parsed['ok']:
        found, answer = get_path(parsed['value'], settings.answer_path)
        check['answer'] = answer if found else None
    else:
        check['errors'].append(error_item('invalid_json', None, parsed['error'] or 'not JSON'))
    is_json, ref = reference_value(reference)
    check['expected'] = _short(ref) if ref is not None else None
    scorer = settings.scorer
    schema = output_schema(settings, kind, choices)
    if parsed['ok']:
        schema_errors = validate(scorer.json_schema if scorer and scorer.json_schema else schema, parsed['value'])
        check['errors'].extend(schema_errors)
    if scorer is None:
        check['category'] = check['errors'][0]['category'] if check['errors'] else None
        return check
    if scorer.type == 'json_valid':
        ok = parsed['ok']
        check['errors'] = [e for e in check['errors'] if e['category'] == 'invalid_json']
    elif scorer.type == 'json_schema':
        ok = parsed['ok'] and not check['errors']
    else:
        check['errors'] = [e for e in check['errors'] if e['category'] == 'invalid_json']
        if parsed['ok']:
            field_errors, passed = check_fields(scorer.fields, parsed['value'], reference)
            check['errors'].extend(field_errors)
            check['partial'] = passed / len(scorer.fields)
            ok = not field_errors
        else:
            check['partial'] = 0.0
            ok = False
    check['ok'] = bool(ok)
    check['value'] = 1.0 if ok else 0.0
    check['category'] = None if ok else (check['errors'][0]['category'] if check['errors'] else 'field_mismatch')
    return check


def mark_answer(check: Dict[str, Any], main_value: Optional[float]) -> Dict[str, Any]:
    """Without a JSON scorer: a parsed reply whose answer the metrics marked wrong is ``wrong_answer``."""
    if check.get('ok') is None and main_value is not None:
        check['ok'] = main_value >= 1
        if check['ok']:
            check['category'] = None  # schema remarks stay listed but did not cost the answer
        elif not check['category']:
            check['category'] = 'wrong_answer'
            check['errors'].append(error_item('wrong_answer', None, 'the answer does not match the reference',
                                              check.get('expected'), _short(check.get('answer'))))
    return check
