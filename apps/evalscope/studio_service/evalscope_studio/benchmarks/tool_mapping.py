"""Field mapping of ``tool_call`` benchmarks (api.md §13.2): rows -> canonical tool-call records.

Slots: ``messages`` (a column holding OpenAI chat messages, list or JSON string) or ``input`` (+ optional
``system``) for the conversation; ``tools`` (OpenAI tool definitions, required); ``tool_calls`` (the
expected calls: ``[{"name", "arguments"}]`` or OpenAI's ``{"function": {...}}`` shape; empty = no call
expected) and/or ``should_call`` (a yes/no column, blank = follow tool_calls; false = the model must not call a
tool, true without expected calls = any valid call passes).

The canonical record adds to the qa/mcq shape::

    {"messages": [...] | null, "tools": [...], "expected_calls": [...], "expect_call": bool,
     "target": "<expected calls as JSON>" | ""}
"""

import json
from typing import Any, Dict, List, Optional

ROLES = ('system', 'user', 'assistant', 'tool')
TRUE_WORDS = ('true', '1', 'yes', 'y', 'call', '是', '应调用', '调用')
FALSE_WORDS = ('false', '0', 'no', 'n', 'none', '否', '不调用', '不应调用')


def mapping_problems(mapping, columns: List[str]) -> List[Dict[str, Any]]:
    """Structural problems of a tool_call mapping (``details`` entries)."""
    from .._compat import detail
    known = set(columns)
    problems = []

    def need(path: str, name: Optional[str]):
        if name is not None and name not in known:
            problems.append(detail(path, f'column "{name}" not found'))

    if mapping.messages is None and mapping.input is None:
        problems.append(detail('mapping.messages', 'give a messages column or an input (question) column'))
    if mapping.messages is not None and mapping.input is not None:
        problems.append(detail('mapping.input', 'give either messages or input, not both'))
    if mapping.messages is not None:
        need('mapping.messages.field', mapping.messages.field)
    if mapping.tools is None:
        problems.append(detail('mapping.tools', 'tool-call benchmarks need a tools column'))
    else:
        need('mapping.tools.field', mapping.tools.field)
    if mapping.tool_calls is None and mapping.should_call is None:
        problems.append(detail('mapping.tool_calls', 'map the expected tool_calls and/or a should_call column'))
    if mapping.tool_calls is not None:
        need('mapping.tool_calls.field', mapping.tool_calls.field)
    if mapping.should_call is not None:
        need('mapping.should_call.field', mapping.should_call.field)
    for slot in ('reference', 'choices', 'answer'):
        if getattr(mapping, slot) is not None:
            problems.append(detail(f'mapping.{slot}', 'tool-call benchmarks use tool_calls, not ' + slot))
    return problems


def _json_value(value: Any, what: str) -> Any:
    if isinstance(value, str):
        text = value.strip()
        if not text:
            return None
        try:
            return json.loads(text)
        except ValueError as exc:
            raise ValueError(f'{what} is not valid JSON: {exc.msg}') from None
    return value


def parse_bool(value: Any, column: str) -> bool:
    if isinstance(value, bool):
        return value
    if isinstance(value, (int, float)):
        return value != 0
    text = str(value if value is not None else '').strip().lower()
    if text in TRUE_WORDS:
        return True
    if text in FALSE_WORDS:
        return False
    raise ValueError(f'column "{column}" is not a yes/no value: {value!r}')


def _messages(value: Any, column: str) -> List[Dict[str, Any]]:
    messages = _json_value(value, f'column "{column}"')
    if isinstance(messages, dict):
        messages = [messages]
    if not isinstance(messages, list) or not messages:
        raise ValueError(f'column "{column}" must hold a non-empty list of chat messages')
    for i, msg in enumerate(messages):
        if not isinstance(msg, dict) or msg.get('role') not in ROLES:
            raise ValueError(f'message {i} of column "{column}" needs a role ({"/".join(ROLES)})')
    return messages


def _content_text(content: Any) -> str:
    if isinstance(content, str):
        return content
    if isinstance(content, list):
        return '\n'.join(str(c.get('text', '')) for c in content if isinstance(c, dict))
    return '' if content is None else str(content)


def map_row(mapping, row: Dict[str, Any], input_text) -> Dict[str, Any]:
    """The tool-call part of a canonical record; ``input_text(row)`` renders ``mapping.input``."""
    from ..scoring.tool_match import normalize_calls, normalize_tools
    record: Dict[str, Any] = {'choices': None, 'system': None, 'messages': None}
    if mapping.messages is not None:
        column = mapping.messages.field
        if column not in row:
            raise ValueError(f'column "{column}" is missing')
        messages = _messages(row.get(column), column)
        record['messages'] = messages
        users = [m for m in messages if m['role'] == 'user']
        record['input'] = _content_text((users or messages)[-1].get('content'))
    else:
        record['input'] = input_text(row)
    column = mapping.tools.field
    try:
        record['tools'] = normalize_tools(row.get(column))
    except ValueError as exc:
        raise ValueError(f'column "{column}": {exc}') from None
    _check_tool_info(record['tools'], column)
    expected: List[Dict[str, Any]] = []
    if mapping.tool_calls is not None:
        column = mapping.tool_calls.field
        try:
            expected = [{'name': c['name'], 'arguments': c['arguments']} for c in normalize_calls(row.get(column))]
        except ValueError as exc:
            raise ValueError(f'column "{column}": {exc}') from None
        for call in expected:
            if not isinstance(call['arguments'], dict):
                raise ValueError(f'column "{column}": arguments of {call["name"]} are not a JSON object')
        declared = {t['function']['name'] for t in record['tools']}
        unknown = [c['name'] for c in expected if c['name'] not in declared]
        if unknown:
            raise ValueError(f'expected call {unknown[0]} is not one of the tools')
    should = row.get(mapping.should_call.field) if mapping.should_call is not None else None
    if should is not None and not (isinstance(should, str) and not should.strip()):
        expect_call = parse_bool(should, mapping.should_call.field)
        if not expect_call and expected:
            raise ValueError(f'column "{mapping.should_call.field}" says no call but tool_calls are given')
    else:
        expect_call = bool(expected)
    record['expected_calls'] = expected
    record['expect_call'] = expect_call
    record['target'] = json.dumps(expected, ensure_ascii=False) if expected else ''
    return record


def tool_info(function: Dict[str, Any]):
    """EvalScope's ``ToolInfo`` of an OpenAI function definition (``description`` is optional in OpenAI's
    format but required by ``ToolInfo``; a missing one is sent as empty)."""
    from evalscope.api.tool import ToolInfo
    return ToolInfo.model_validate(dict(function, description=function.get('description') or ''))


def _check_tool_info(tools: List[Dict[str, Any]], column: str) -> None:
    """The run converts tools with EvalScope's ``ToolInfo``; reject what it cannot take while mapping."""
    try:
        import evalscope.api.tool  # noqa: F401
    except ImportError:  # pragma: no cover -- EvalScope is always there at run time
        return
    for tool in tools:
        try:
            tool_info(tool['function'])
        except Exception as exc:  # noqa: BLE001 -- pydantic ValidationError, message is enough
            first = str(exc).splitlines()
            raise ValueError(f'column "{column}": tool {tool["function"]["name"]} is not usable: '
                             f'{first[1] if len(first) > 1 else first[0]}') from None


def rendered_messages(record: Dict[str, Any], system_prompt: Optional[str]) -> List[Dict[str, str]]:
    """What the model receives (the tools travel next to the messages)."""
    if record.get('messages'):
        out = [{'role': m['role'], 'content': _content_text(m.get('content'))} for m in record['messages']]
        if system_prompt and not any(m['role'] == 'system' for m in out):
            out.insert(0, {'role': 'system', 'content': system_prompt})
        return out
    system = record.get('system') if record.get('system') is not None else system_prompt
    return ([{'role': 'system', 'content': system}] if system else []) + [{'role': 'user', 'content': record['input']}]
