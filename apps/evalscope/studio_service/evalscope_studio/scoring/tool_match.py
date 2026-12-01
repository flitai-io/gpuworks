"""Tool-call matching: the model's ``tool_calls`` against the expected calls (api.md §13).

Pure Python, shared by the evaluation child (``plugins.tool_call``) and ``POST /structured/test``.
A call is ``{"name": str, "arguments": dict | str}``; expected calls come from the dataset in that shape
or in OpenAI's ``{"type": "function", "function": {"name", "arguments"}}`` shape (arguments may be a
JSON string). The result is a StructuredCheck dict with ``kind: "tool_call"`` (see :mod:`.structured`).
"""

import json
from typing import Any, Dict, List, Literal, Optional, Tuple

from pydantic import BaseModel, ConfigDict, Field

from .structured import _short, as_number, error_item, normalize_text, split_path


class ToolMatchOptions(BaseModel):
    """Tool-call settings of a ``tool_call`` benchmark (custom benchmark ``scoring.tool_call`` or a
    task's ``scoring.per_benchmark[ref].tool_call``)."""

    model_config = ConfigDict(extra='forbid')

    #: request ``tool_choice``: auto (the model decides; needed for "should not call" rows), required, none
    tool_choice: Literal['auto', 'required', 'none'] = 'auto'
    #: loose: "5" equals 5 and "true" equals true; strict: JSON types must match too
    arguments: Literal['loose', 'strict'] = 'loose'
    #: argument paths left out of the comparison (a.b, items[0]); a bare name matches that key at any depth
    ignore_fields: List[str] = Field(default_factory=list)
    number_tolerance: float = Field(default=1e-6, ge=0)
    string_normalize: Literal['none', 'trim', 'trim_lower'] = 'trim'
    order: Literal['any', 'strict'] = 'any'
    allow_extra_calls: bool = False
    #: arguments the model passes beyond the expected ones are accepted (e.g. optional parameters)
    allow_extra_args: bool = False
    #: also validate the model's arguments against the tool's JSON Schema
    validate_schema: bool = True


def parse_options(value: Any) -> ToolMatchOptions:
    if value is None:
        return ToolMatchOptions()
    return value if isinstance(value, ToolMatchOptions) else ToolMatchOptions.model_validate(value)


# ---------------------------------------------------------------------------------- normalising calls


def normalize_call(call: Any) -> Dict[str, Any]:
    """``{"name", "arguments", "parse_error"}`` from any accepted call shape (ValueError when unusable)."""
    if not isinstance(call, dict):
        raise ValueError(f'a tool call must be an object, got {type(call).__name__}')
    fn = call.get('function') if isinstance(call.get('function'), dict) else call
    name = fn.get('name')
    if not isinstance(name, str) or not name:
        raise ValueError('a tool call needs a function name')
    args = fn.get('arguments', fn.get('parameters', {}))
    error = call.get('parse_error')
    if isinstance(args, str):
        text = args.strip() or '{}'
        try:
            args = json.loads(text)
        except ValueError as exc:
            args, error = text, f'arguments are not JSON: {exc}'
    if args is None:
        args = {}
    if not isinstance(args, (dict, str)):
        raise ValueError('tool call arguments must be an object')
    return {'name': name, 'arguments': args, 'parse_error': error}


def normalize_calls(value: Any) -> List[Dict[str, Any]]:
    """A list of calls from a list, one call object or a JSON string of either (ValueError when unusable)."""
    if value is None or value == '':
        return []
    if isinstance(value, str):
        try:
            value = json.loads(value)
        except ValueError as exc:
            raise ValueError(f'expected tool calls are not JSON: {exc}') from None
    if isinstance(value, dict):
        value = [value]
    if not isinstance(value, list):
        raise ValueError('expected tool calls must be a list')
    return [normalize_call(v) for v in value]


def normalize_tools(value: Any) -> List[Dict[str, Any]]:
    """OpenAI tool definitions ``[{"type": "function", "function": {"name", "parameters", ...}}]``; a bare
    function object is wrapped (ValueError when unusable)."""
    if isinstance(value, str):
        try:
            value = json.loads(value)
        except ValueError as exc:
            raise ValueError(f'tools are not JSON: {exc}') from None
    if isinstance(value, dict):
        value = [value]
    if not isinstance(value, list) or not value:
        raise ValueError('tools must be a non-empty list of tool definitions')
    out = []
    for i, tool in enumerate(value):
        if not isinstance(tool, dict):
            raise ValueError(f'tool {i} is not an object')
        fn = tool.get('function') if tool.get('type', 'function') == 'function' and 'function' in tool else tool
        if not isinstance(fn, dict) or not isinstance(fn.get('name'), str) or not fn['name']:
            raise ValueError(f'tool {i} has no function name')
        params = fn.get('parameters')
        if params is None:
            fn = dict(fn, parameters={'type': 'object', 'properties': {}})
        elif not isinstance(params, dict):
            raise ValueError(f'tool {fn["name"]}: parameters must be a JSON Schema object')
        out.append({'type': 'function', 'function': fn})
    return out


# ---------------------------------------------------------------------------------- comparing arguments


def _ignored(path: List[Any], ignore: List[List[Any]]) -> bool:
    for rule in ignore:
        if len(rule) == 1 and path and path[-1] == rule[0]:
            return True
        if path[:len(rule)] == rule:
            return True
    return False


def _loose_scalar(expected: Any, actual: Any) -> Tuple[bool, Any, Any]:
    if isinstance(expected, bool) or isinstance(actual, bool):
        def as_bool(v):
            if isinstance(v, bool):
                return v
            if isinstance(v, str) and v.strip().lower() in ('true', 'false'):
                return v.strip().lower() == 'true'
            return v
        return True, as_bool(expected), as_bool(actual)
    return False, expected, actual


def compare_values(expected: Any, actual: Any, opts: ToolMatchOptions, path: List[Any],
                   ignore: List[List[Any]], errors: List[Dict[str, Any]]) -> None:
    """Append ``wrong_arguments`` items for every difference below ``path``."""
    from .structured import format_path
    where = format_path(path)
    if isinstance(expected, dict):
        if not isinstance(actual, dict):
            errors.append(error_item('wrong_arguments', where, 'expected an object', _short(expected), _short(actual)))
            return
        for key, value in expected.items():
            sub = path + [key]
            if _ignored(sub, ignore):
                continue
            if key not in actual:
                errors.append(error_item('wrong_arguments', format_path(sub), 'argument missing', _short(value)))
                continue
            compare_values(value, actual[key], opts, sub, ignore, errors)
        if not opts.allow_extra_args:
            for key in actual:
                sub = path + [key]
                if key not in expected and not _ignored(sub, ignore):
                    errors.append(error_item('wrong_arguments', format_path(sub), 'unexpected argument', None,
                                             _short(actual[key])))
        return
    if isinstance(expected, list):
        if not isinstance(actual, list):
            errors.append(error_item('wrong_arguments', where, 'expected a list', _short(expected), _short(actual)))
            return
        if len(expected) != len(actual):
            errors.append(error_item('wrong_arguments', where, f'{len(actual)} items instead of {len(expected)}',
                                     _short(expected), _short(actual)))
            return
        for i, (e, a) in enumerate(zip(expected, actual)):
            compare_values(e, a, opts, path + [i], ignore, errors)
        return
    if opts.arguments == 'strict':
        same_type = (type(expected) is type(actual)) or (
            isinstance(expected, (int, float)) and isinstance(actual, (int, float))
            and not isinstance(expected, bool) and not isinstance(actual, bool))
        if not same_type:
            errors.append(error_item('wrong_arguments', where,
                                     f'type {type(actual).__name__} instead of {type(expected).__name__}',
                                     _short(expected), _short(actual)))
            return
    else:
        is_bool, expected, actual = _loose_scalar(expected, actual)
        if is_bool:
            if expected != actual:
                errors.append(error_item('wrong_arguments', where, 'values differ', expected, actual))
            return
    e_num, a_num = as_number(expected), as_number(actual)
    numeric = isinstance(expected, (int, float)) and not isinstance(expected, bool)
    if numeric or (opts.arguments == 'loose' and e_num is not None and a_num is not None
                   and not (isinstance(expected, str) and isinstance(actual, str))):
        if e_num is None or a_num is None or abs(e_num - a_num) > opts.number_tolerance:
            errors.append(error_item('wrong_arguments', where, 'values differ', _short(expected), _short(actual)))
        return
    if isinstance(expected, str) and isinstance(actual, str):
        if normalize_text(expected, opts.string_normalize) != normalize_text(actual, opts.string_normalize):
            errors.append(error_item('wrong_arguments', where, 'values differ', _short(expected), _short(actual)))
        return
    if expected != actual:
        errors.append(error_item('wrong_arguments', where, 'values differ', _short(expected), _short(actual)))


def _schema_errors(call: Dict[str, Any], tools: List[Dict[str, Any]]) -> List[Dict[str, Any]]:
    tool = next((t['function'] for t in tools if t['function']['name'] == call['name']), None)
    if tool is None or not isinstance(call['arguments'], dict):
        return []
    from .structured import validate
    items = validate(tool.get('parameters') or {'type': 'object'}, call['arguments'])
    for item in items:
        item['category'] = 'schema_violation'
        item['path'] = f'{call["name"]}.{item["path"]}' if item['path'] != '$' else call['name']
    return items


def _call_errors(expected: Dict[str, Any], actual: Dict[str, Any], opts: ToolMatchOptions,
                 tools: List[Dict[str, Any]], ignore: List[List[Any]]) -> List[Dict[str, Any]]:
    if actual['name'] != expected['name']:
        return [error_item('wrong_function', None, f'called {actual["name"]} instead of {expected["name"]}',
                           expected['name'], actual['name'])]
    if actual.get('parse_error') or not isinstance(actual['arguments'], dict):
        return [error_item('invalid_arguments', actual['name'], actual.get('parse_error') or 'not an object', None,
                           _short(actual['arguments']))]
    errors: List[Dict[str, Any]] = []
    compare_values(expected['arguments'], actual['arguments'], opts, [], ignore, errors)
    for item in errors:
        item['path'] = f'{actual["name"]}.{item["path"]}' if item['path'] != '$' else actual['name']
    if opts.validate_schema:
        errors.extend(_schema_errors(actual, tools))
    return errors


# ---------------------------------------------------------------------------------- matching a row


def _result(ok: bool, errors: List[Dict[str, Any]], actual, expected, expect_call: bool,
            mode: str = 'tools') -> Dict[str, Any]:
    return {'kind': 'tool_call', 'mode': mode, 'fallback_reason': None, 'parsed': None, 'parse_error': None,
            'parse_how': None, 'answer': None, 'actual_calls': [{'name': c['name'], 'arguments': c['arguments']}
                                                               for c in actual],
            'expected_calls': expected, 'expect_call': expect_call, 'expected': None, 'ok': ok,
            'value': 1.0 if ok else 0.0, 'partial': None,
            'category': None if ok else (errors[0]['category'] if errors else 'wrong_arguments'), 'errors': errors}


def match(actual_raw: Any, expected_raw: Any, expect_call: Optional[bool], tools_raw: Any,
          options: Any = None) -> Dict[str, Any]:
    """Score one row. ``expect_call`` None = "call iff calls are expected"."""
    opts = parse_options(options)
    try:
        tools = normalize_tools(tools_raw) if tools_raw else []
    except ValueError:
        tools = []
    actual = normalize_calls(actual_raw)
    expected = [{'name': c['name'], 'arguments': c['arguments']} for c in normalize_calls(expected_raw)]
    if expect_call is None:
        expect_call = bool(expected)
    ignore = [split_path(p) for p in opts.ignore_fields if p.strip()]
    if not expect_call:
        if actual:
            names = ', '.join(c['name'] for c in actual)
            return _result(False, [error_item('unexpected_call', None, f'called {names}; no call was expected', None,
                                              [c['name'] for c in actual])], actual, expected, expect_call)
        return _result(True, [], actual, expected, expect_call)
    if not actual:
        return _result(False, [error_item('missing_call', None, 'no tool call', [c['name'] for c in expected])],
                       actual, expected, expect_call)
    if not expected:  # "should call" without ground truth: any declared tool with valid arguments passes
        errors = []
        declared = {t['function']['name'] for t in tools}
        for call in actual:
            if declared and call['name'] not in declared:
                errors.append(error_item('wrong_function', None, f'{call["name"]} is not one of the tools',
                                         sorted(declared), call['name']))
            elif call.get('parse_error') or not isinstance(call['arguments'], dict):
                errors.append(error_item('invalid_arguments', call['name'], call.get('parse_error') or 'not an object'))
            elif opts.validate_schema:
                errors.extend(_schema_errors(call, tools))
        return _result(not errors, errors, actual, expected, expect_call)
    errors = _match_calls(expected, actual, opts, tools, ignore)
    return _result(not errors, errors, actual, expected, expect_call)


def _match_calls(expected, actual, opts, tools, ignore) -> List[Dict[str, Any]]:
    if opts.order == 'strict':
        pairs_errors: List[Dict[str, Any]] = []
        for i, exp in enumerate(expected):
            if i >= len(actual):
                pairs_errors.append(error_item('call_count', None, f'{len(actual)} calls instead of {len(expected)}',
                                               len(expected), len(actual)))
                break
            pairs_errors.extend(_call_errors(exp, actual[i], opts, tools, ignore))
        if len(actual) > len(expected) and not opts.allow_extra_calls:
            pairs_errors.append(error_item('call_count', None, f'{len(actual)} calls instead of {len(expected)}',
                                           len(expected), len(actual)))
        if pairs_errors and not _match_calls(expected, actual, opts.model_copy(update={'order': 'any'}), tools,
                                             ignore):
            return [error_item('order_mismatch', None, 'the calls are right but in a different order',
                               [c['name'] for c in expected], [c['name'] for c in actual])]
        return pairs_errors
    remaining = list(range(len(actual)))
    errors: List[Dict[str, Any]] = []
    for exp in expected:
        exact = next((i for i in remaining if not _call_errors(exp, actual[i], opts, tools, ignore)), None)
        if exact is not None:
            remaining.remove(exact)
            continue
        same_name = next((i for i in remaining if actual[i]['name'] == exp['name']), None)
        if same_name is not None:
            errors.extend(_call_errors(exp, actual[same_name], opts, tools, ignore))
            remaining.remove(same_name)
        elif remaining:
            errors.extend(_call_errors(exp, actual[remaining.pop(0)], opts, tools, ignore))
        else:
            errors.append(error_item('call_count', None, f'{len(actual)} calls instead of {len(expected)}',
                                     len(expected), len(actual)))
            break
    if remaining and not opts.allow_extra_calls:
        names = [actual[i]['name'] for i in remaining]
        errors.append(error_item('call_count', None, f'{len(remaining)} extra call(s): {", ".join(names)}',
                                 len(expected), len(actual)))
    return errors
