"""Field mapping: arbitrary source rows -> canonical studio records (api.md §9).

A canonical record is what ``data/<subset>.jsonl`` holds and what the studio adapters read:

    {"id": "q1", "subset": "geo", "input": "...", "target": "Paris" | "B" | null,
     "choices": [...] | null, "system": "..." | null, "row": {<kept source columns>},
     "source_file": "faq.jsonl", "source_line": 1}
"""

import hashlib
import json
import re
from typing import Any, Dict, List, Literal, Optional, Tuple, Union

from pydantic import BaseModel, ConfigDict, Field, model_validator

LETTERS = 'ABCDEFGHIJ'
MAX_SUBSETS = 64
PLACEHOLDER_RE = re.compile(r'\{([^{}]+)\}')
QA_DEFAULT_PROMPT = '{question}'


class _Strict(BaseModel):
    model_config = ConfigDict(extra='forbid')


class FieldRef(_Strict):
    field: str = Field(min_length=1)


class InputMap(_Strict):
    field: Optional[str] = None
    template: Optional[str] = None

    @model_validator(mode='after')
    def _one(self):
        if (self.field is None) == (self.template is None):
            raise ValueError('give exactly one of field or template')
        return self


class SystemMap(_Strict):
    field: Optional[str] = None
    value: Optional[str] = None

    @model_validator(mode='after')
    def _one(self):
        if (self.field is None) == (self.value is None):
            raise ValueError('give exactly one of field or value')
        return self


class ChoicesMap(_Strict):
    fields: Optional[List[str]] = None
    field: Optional[str] = None

    @model_validator(mode='after')
    def _one(self):
        if (self.fields is None) == (self.field is None):
            raise ValueError('give exactly one of fields or field')
        if self.fields is not None and not 2 <= len(self.fields) <= len(LETTERS):
            raise ValueError(f'fields must list 2-{len(LETTERS)} columns')
        return self


class AnswerMap(_Strict):
    field: str = Field(min_length=1)
    format: Literal['letter', 'index', 'text'] = 'letter'


class Mapping(_Strict):
    #: required for qa/mcq; tool_call takes ``input`` or ``messages``
    input: Optional[InputMap] = None
    reference: Optional[FieldRef] = None
    system: Optional[SystemMap] = None
    choices: Optional[ChoicesMap] = None
    answer: Optional[AnswerMap] = None
    id: Optional[FieldRef] = None
    subset: Optional[FieldRef] = None
    keep_fields: Optional[List[str]] = None
    #: tool_call benchmarks (benchmarks/tool_mapping.py)
    messages: Optional[FieldRef] = None
    tools: Optional[FieldRef] = None
    tool_calls: Optional[FieldRef] = None
    should_call: Optional[FieldRef] = None


class PromptConfig(_Strict):
    prompt_template: Optional[str] = None
    system_prompt: Optional[str] = None


Kind = Literal['qa', 'mcq', 'tool_call']


def default_prompt_template(kind: str) -> str:
    if kind == 'mcq':
        from evalscope.utils.multi_choices import MultipleChoiceTemplate
        return MultipleChoiceTemplate.SINGLE_ANSWER
    return QA_DEFAULT_PROMPT


def mapping_problems(kind: str, mapping: Mapping, prompt: PromptConfig, columns: List[str]) -> List[Dict[str, Any]]:
    """Structural problems of a mapping against the known columns (``details`` entries)."""
    from .._compat import detail
    problems = []
    known = set(columns)

    def need(path: str, name: Optional[str]):
        if name is not None and name not in known:
            problems.append(detail(path, f'column "{name}" not found'))

    if mapping.input is None:
        if kind != 'tool_call':
            problems.append(detail('mapping.input', 'the question (input) is required'))
    elif mapping.input.field is not None:
        need('mapping.input.field', mapping.input.field)
    else:
        names = PLACEHOLDER_RE.findall(mapping.input.template or '')
        if not names:
            problems.append(detail('mapping.input.template', 'template uses no {column}'))
        for name in names:
            need('mapping.input.template', name)
    if mapping.reference is not None:
        need('mapping.reference.field', mapping.reference.field)
    if mapping.system is not None and mapping.system.field is not None:
        need('mapping.system.field', mapping.system.field)
    if mapping.id is not None:
        need('mapping.id.field', mapping.id.field)
    if mapping.subset is not None:
        need('mapping.subset.field', mapping.subset.field)
    for i, name in enumerate(mapping.keep_fields or []):
        need(f'mapping.keep_fields.{i}', name)
    if kind == 'tool_call':
        from .tool_mapping import mapping_problems as tool_problems
        problems.extend(tool_problems(mapping, columns))
    elif kind == 'mcq':
        if mapping.choices is None:
            problems.append(detail('mapping.choices', 'multiple-choice benchmarks need choices'))
        else:
            for i, name in enumerate(mapping.choices.fields or []):
                need(f'mapping.choices.fields.{i}', name)
            if mapping.choices.field is not None:
                need('mapping.choices.field', mapping.choices.field)
        if mapping.answer is None:
            problems.append(detail('mapping.answer', 'multiple-choice benchmarks need an answer column'))
        else:
            need('mapping.answer.field', mapping.answer.field)
    else:
        if mapping.choices is not None:
            problems.append(detail('mapping.choices', 'only multiple-choice benchmarks take choices'))
        if mapping.answer is not None:
            problems.append(detail('mapping.answer', 'question-answer benchmarks use reference, not answer'))
    if kind != 'tool_call':
        for slot in ('messages', 'tools', 'tool_calls', 'should_call'):
            if getattr(mapping, slot) is not None:
                problems.append(detail(f'mapping.{slot}', 'only tool-call benchmarks take ' + slot))
    problems.extend(prompt_problems(kind, prompt))
    return problems


def prompt_problems(kind: str, prompt: PromptConfig) -> List[Dict[str, Any]]:
    from .._compat import detail
    template = prompt.prompt_template
    if template is None:
        return []
    try:
        if kind == 'mcq':
            if '{question}' not in template or '{choices}' not in template:
                return [detail('prompt.prompt_template', 'a multiple-choice template needs {question} and {choices}')]
            template.format(question='q', choices='A) x', letters='A,B')
        else:
            if '{question}' not in template:
                return [detail('prompt.prompt_template', 'the template needs {question}')]
            template.format(question='q')
    except (KeyError, IndexError, ValueError) as exc:
        return [detail('prompt.prompt_template',
                       f'template cannot be filled: {exc!r}; write literal braces as {{{{ }}}}')]
    return []


def _text(value: Any) -> str:
    if value is None:
        return ''
    if isinstance(value, str):
        return value
    if isinstance(value, bool):
        return 'true' if value else 'false'
    if isinstance(value, (int, float)):
        return str(value)
    return json.dumps(value, ensure_ascii=False)


def render_template(template: str, row: Dict[str, Any]) -> str:
    return PLACEHOLDER_RE.sub(lambda m: _text(row.get(m.group(1))) if m.group(1) in row else m.group(0), template)


def _blank(value: Any) -> bool:
    return value is None or (isinstance(value, str) and not value.strip()) or value == []


def _choices(mapping: Mapping, row: Dict[str, Any]) -> List[str]:
    ch = mapping.choices
    if ch.fields is not None:
        return [_text(row.get(c)).strip() for c in ch.fields if not _blank(row.get(c))]
    value = row.get(ch.field)
    if isinstance(value, list):
        return [_text(v).strip() for v in value if not _blank(v)]
    if isinstance(value, str):
        text = value.strip()
        if text.startswith('['):
            try:
                parsed = json.loads(text)
                if isinstance(parsed, list):
                    return [_text(v).strip() for v in parsed if not _blank(v)]
            except json.JSONDecodeError:
                pass
        return [part.strip() for part in text.split('|') if part.strip()]
    raise ValueError(f'column "{ch.field}" is not a list of options')


def _answer_letter(fmt: str, value: Any, choices: List[str]) -> str:
    if fmt == 'letter':
        letter = _text(value).strip().upper().rstrip('.')
        if len(letter) != 1 or letter not in LETTERS[:len(choices)]:
            raise ValueError(f'answer "{_text(value)}" is not one of {LETTERS[0]}-{LETTERS[len(choices) - 1]}')
        return letter
    if fmt == 'index':
        try:
            index = int(_text(value).strip())
        except ValueError:
            raise ValueError(f'answer "{_text(value)}" is not an option index') from None
        if not 0 <= index < len(choices):
            raise ValueError(f'answer index {index} is out of range 0-{len(choices) - 1}')
        return LETTERS[index]
    text = _text(value).strip()
    if text not in choices:
        raise ValueError(f'answer "{text}" is not one of the options')
    return LETTERS[choices.index(text)]


def _input_text(mapping: Mapping, row: Dict[str, Any]) -> str:
    if mapping.input.field is not None:
        if mapping.input.field not in row:
            raise ValueError(f'column "{mapping.input.field}" is missing')
        value = row.get(mapping.input.field)
        if _blank(value):
            raise ValueError(f'column "{mapping.input.field}" is empty')
        text = _text(value)
    else:
        missing = [n for n in PLACEHOLDER_RE.findall(mapping.input.template) if n not in row]
        if missing:
            raise ValueError(f'column "{missing[0]}" is missing')
        text = render_template(mapping.input.template, row)
    return text


def map_row(kind: str, mapping: Mapping, row: Dict[str, Any]) -> Dict[str, Any]:
    """One source row -> canonical record (without subset normalisation); ValueError on a bad row."""
    if kind == 'tool_call':
        from .tool_mapping import map_row as map_tool_row
        record = map_tool_row(mapping, row, lambda r: _input_text(mapping, r))
    else:
        record = {'input': _input_text(mapping, row), 'target': None, 'choices': None, 'system': None}
    if kind == 'mcq':
        choices = _choices(mapping, row)
        if not 2 <= len(choices) <= len(LETTERS):
            raise ValueError(f'{len(choices)} options; 2-{len(LETTERS)} are needed')
        if mapping.answer.field not in row or _blank(row.get(mapping.answer.field)):
            raise ValueError(f'column "{mapping.answer.field}" is empty')
        record['choices'] = choices
        record['target'] = _answer_letter(mapping.answer.format, row.get(mapping.answer.field), choices)
    elif mapping.reference is not None:
        value = row.get(mapping.reference.field)
        if _blank(value):
            raise ValueError(f'column "{mapping.reference.field}" is empty')
        record['target'] = _text(value).strip()
    if mapping.system is not None:
        record['system'] = mapping.system.value if mapping.system.value is not None else (
            _text(row.get(mapping.system.field)) or None)
    if mapping.id is not None:
        value = row.get(mapping.id.field)
        if _blank(value):
            raise ValueError(f'column "{mapping.id.field}" is empty')
        record['id'] = _text(value).strip()
    record['raw_subset'] = _text(row.get(mapping.subset.field)).strip() if mapping.subset is not None else 'default'
    if not record['raw_subset']:
        raise ValueError(f'column "{mapping.subset.field}" is empty')
    keep = mapping.keep_fields
    record['row'] = dict(row) if keep is None else {k: row.get(k) for k in keep}
    return record


class SubsetNamer:
    """Normalises subset names without merging different originals.

    Lower-case letters (any script, so Chinese category names stay readable), digits, ``_`` and ``-``
    are kept; everything else becomes ``_``. The name is a file name (``data/<subset>.jsonl``) and a
    report subset label.
    """

    def __init__(self):
        self.by_raw: Dict[str, str] = {}
        self.taken: Dict[str, str] = {}

    def __call__(self, raw: str) -> str:
        if raw in self.by_raw:
            return self.by_raw[raw]
        name = re.sub(r'[^\w-]', '_', raw.lower()).strip('_')[:48]
        if name.endswith('_test'):  # LocalDataLoader would read <subset>_test.jsonl for subset <subset>
            name = name[:-5] + '-test'
        if not name or (name in self.taken and self.taken[name] != raw):
            name = (name + '_' if name else 's_') + hashlib.sha1(raw.encode()).hexdigest()[:6]
        self.by_raw[raw] = name
        self.taken[name] = raw
        return name


def build_records(kind: str, mapping: Mapping, sources: List[Tuple[str, Any]]) -> Tuple[
        List[Dict[str, Any]], List[Dict[str, Any]], int]:
    """Map every row of ``sources`` = [(file name, iterator of (line,row,error))].

    Returns ``(records, errors, error_count)`` where errors are ``{"file","line","message"}``
    (all of them; callers cap what they report).
    """
    records: List[Dict[str, Any]] = []
    errors: List[Dict[str, Any]] = []
    namer = SubsetNamer()
    seen_ids: Dict[str, Tuple[str, int]] = {}
    for file_name, rows in sources:
        for line, row, error in rows:
            if error is not None:
                errors.append({'file': file_name, 'line': line, 'message': error})
                continue
            try:
                record = map_row(kind, mapping, row)
            except ValueError as exc:
                errors.append({'file': file_name, 'line': line, 'message': str(exc)})
                continue
            record['subset'] = namer(record.pop('raw_subset'))
            if 'id' not in record:
                record['id'] = f'{file_name}:{line}'
            if record['id'] in seen_ids:
                first = seen_ids[record['id']]
                errors.append({'file': file_name, 'line': line,
                               'message': f'duplicate id "{record["id"]}" (first at {first[0]}:{first[1]})'})
                continue
            seen_ids[record['id']] = (file_name, line)
            record['source_file'] = file_name
            record['source_line'] = line
            records.append(record)
    return records, errors, len(errors)


def public_record(record: Dict[str, Any]) -> Dict[str, Any]:
    """The record shape the API shows (preview, rows)."""
    out = {'id': record['id'], 'subset': record['subset'], 'input': record['input'], 'target': record['target'],
           'choices': record['choices']}
    if 'tools' in record:  # tool_call
        out.update(tools=record['tools'], expected_calls=record['expected_calls'], expect_call=record['expect_call'])
    return out


def rendered_messages(kind: str, record: Dict[str, Any], prompt: PromptConfig) -> List[Dict[str, str]]:
    """The messages the model receives, rendered exactly as the studio adapters do at run time."""
    template = prompt.prompt_template or default_prompt_template(kind)
    if kind == 'tool_call':
        from .tool_mapping import rendered_messages as tool_messages
        if record.get('messages'):
            return tool_messages(record, prompt.system_prompt)
        return tool_messages(dict(record, input=template.format(question=record['input'])), prompt.system_prompt)
    if kind == 'mcq':
        from evalscope.utils.multi_choices import prompt as mcq_prompt
        content = mcq_prompt(question=record['input'], choices=record['choices'], template=template)
    else:
        content = template.format(question=record['input'])
    system = record.get('system') if record.get('system') is not None else prompt.system_prompt
    messages = [{'role': 'system', 'content': system}] if system else []
    messages.append({'role': 'user', 'content': content})
    return messages


SUGGEST_INPUT = ('question', 'query', 'prompt', 'input', 'instruction', 'problem', 'stem', '问题', '题目', '题干',
                 '提问')
SUGGEST_ANSWER = ('answer', 'label', 'gold', 'response', 'target', 'output', 'reference', '答案', '标准答案',
                  '参考答案', '正确答案')
SUGGEST_ID = ('id', 'qid', 'uid', 'idx', 'question_id', '编号', '序号')
SUGGEST_SUBSET = ('subset', 'category', 'subject', 'domain', '类别', '分类', '科目', '子集')
SUGGEST_SYSTEM = ('system', 'system_prompt')
SUGGEST_OPTIONS = ('options', 'choices')
SUGGEST_TOOLS = ('tools', 'functions', 'tool_definitions')
SUGGEST_MESSAGES = ('messages', 'conversation', 'conversations', 'dialog')
SUGGEST_CALLS = ('tool_calls', 'expected_tool_calls', 'expected_calls', 'calls', 'function_calls', 'ground_truth')
SUGGEST_SHOULD = ('should_call', 'should_call_tool', 'need_call', 'call_expected')


def suggest_mapping(columns: List[Dict[str, Any]]) -> Dict[str, Any]:
    """Heuristic first guess from column names (api.md §9.1 ``suggested``)."""
    names = [c['name'] for c in columns]
    lower = {n.lower(): n for n in names}

    def pick(candidates):
        for cand in candidates:
            if cand in lower:
                return lower[cand]
        return None

    tools = pick(SUGGEST_TOOLS)
    if tools:
        mapping_tc: Dict[str, Any] = {'tools': {'field': tools}}
        for key, cands in (('messages', SUGGEST_MESSAGES), ('tool_calls', SUGGEST_CALLS),
                           ('should_call', SUGGEST_SHOULD), ('id', SUGGEST_ID), ('subset', SUGGEST_SUBSET)):
            found = pick(cands)
            if found:
                mapping_tc[key] = {'field': found}
        if 'messages' not in mapping_tc and pick(SUGGEST_INPUT):
            mapping_tc['input'] = {'field': pick(SUGGEST_INPUT)}
        return {'kind': 'tool_call', 'mapping': mapping_tc}
    letters = [n for n in names if n.strip().upper() in LETTERS and len(n.strip()) == 1]
    letters.sort(key=lambda n: n.strip().upper())
    options = pick(SUGGEST_OPTIONS)
    mapping: Dict[str, Any] = {}
    inp = pick(SUGGEST_INPUT)
    if inp:
        mapping['input'] = {'field': inp}
    answer = pick(SUGGEST_ANSWER)
    kind = 'mcq' if (len(letters) >= 2 or options) else 'qa'
    if kind == 'mcq':
        mapping['choices'] = {'fields': letters} if len(letters) >= 2 else {'field': options}
        if answer:
            mapping['answer'] = {'field': answer, 'format': 'letter'}
    elif answer:
        mapping['reference'] = {'field': answer}
    for key, cands in (('system', SUGGEST_SYSTEM), ('id', SUGGEST_ID), ('subset', SUGGEST_SUBSET)):
        found = pick(cands)
        if found and found not in (inp, answer):
            mapping[key] = {'field': found}
    return {'kind': kind, 'mapping': mapping}


def parse_mapping(data: Union[Mapping, Dict[str, Any]]) -> Mapping:
    return data if isinstance(data, Mapping) else Mapping.model_validate(data)
