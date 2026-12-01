"""LLM judge templates: prompt + label scale compiled into EvalScope's ``judge.contract`` (api.md §10.2).

EvalScope fills ``{question}``, ``{pred}``, ``{gold}`` at run time (``metrics/judge/llm_judge.py``
``build_prompt``) and appends the reply-format instruction of the output contract
(``api/judge/contracts.py`` ``OutputContract.instruction``). ``{scale}`` is ours: it is replaced by the
rendered label table when the template is compiled.
"""

import re
from typing import Any, Dict, List, Literal, Optional

from pydantic import BaseModel, ConfigDict, Field

from .. import _compat as core

SCALE = '{scale}'
_collection = core.JsonCollection('judges', 'judge template')


class Label(BaseModel):
    model_config = ConfigDict(extra='forbid')
    label: str = Field(min_length=1, max_length=64)
    score: float = Field(ge=0.0, le=1.0)
    description: str = ''


class ModelRef(BaseModel):
    model_config = ConfigDict(extra='forbid')
    source: Literal['platform', 'endpoint']
    endpoint_id: Optional[str] = None
    model: str = Field(min_length=1)


class JudgeBody(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str = Field(min_length=1, max_length=200)
    description: str = ''
    score_type: Literal['pattern', 'numeric'] = 'pattern'
    system_prompt: Optional[str] = None
    prompt_template: str = Field(min_length=1)
    labels: List[Label] = Field(default_factory=list)
    requires_reference: bool = True
    default_judge_model: Optional[ModelRef] = None
    generation_config: Dict[str, Any] = Field(default_factory=dict)
    repeats: int = Field(default=1, ge=1, le=10)
    aggregation: Literal['mean', 'median', 'majority_vote'] = 'mean'


class JudgeUpdate(JudgeBody):
    revision: int


class JudgeDraft(JudgeBody):
    """A template as sent by the editor: saved fields may come along and are ignored."""

    model_config = ConfigDict(extra='ignore')


class RenderRequest(BaseModel):
    model_config = ConfigDict(extra='forbid')
    template: JudgeDraft
    sample: Dict[str, str] = Field(default_factory=dict)


class TestRow(BaseModel):
    model_config = ConfigDict(extra='forbid')
    question: str = ''
    pred: str = ''
    gold: str = ''


class TestRequest(BaseModel):
    model_config = ConfigDict(extra='forbid')
    template: JudgeDraft
    judge_model: Optional[ModelRef] = None
    api_keys: Dict[str, str] = Field(default_factory=dict)
    rows: List[TestRow] = Field(min_length=1, max_length=5)


def _builtin() -> List[Dict[str, Any]]:
    from evalscope.metrics.judge.llm_judge import DEFAULT_NUMERIC_SCORE_TEMPLATE, DEFAULT_PROMPT_TEMPLATE
    common = {'builtin': True, 'system_prompt': None, 'default_judge_model': None,
              'generation_config': {'temperature': 0, 'max_tokens': 4096}, 'repeats': 1, 'aggregation': 'mean',
              'revision': 1}
    return [
        dict(common, id='builtin:strict-correctness', name='Strict correctness (A/B)',
             description='EvalScope default: CORRECT / INCORRECT against the reference answer',
             score_type='pattern', prompt_template=DEFAULT_PROMPT_TEMPLATE,
             labels=[{'label': 'A', 'score': 1.0, 'description': 'CORRECT'},
                     {'label': 'B', 'score': 0.0, 'description': 'INCORRECT'}],
             requires_reference=True),
        dict(common, id='builtin:quality-0-1', name='Quality 0-1',
             description='EvalScope default numeric rating without a reference answer',
             score_type='numeric', prompt_template=DEFAULT_NUMERIC_SCORE_TEMPLATE, labels=[],
             requires_reference=False),
        dict(common, id='builtin:three-level', name='正确 / 部分正确 / 错误',
             description='Three grades against the reference answer: 1, 0.5, 0',
             score_type='pattern',
             prompt_template=('请对照参考答案判断回答是否正确。\n\n[问题]\n{question}\n\n[参考答案]\n{gold}\n\n[回答]\n{pred}\n\n'
                              '只看回答与参考答案在事实与结论上是否一致，不考虑措辞与长度。评分标准：\n{scale}'),
             labels=[{'label': 'correct', 'score': 1.0, 'description': '正确：结论与参考答案一致'},
                     {'label': 'partial', 'score': 0.5, 'description': '部分正确：方向对但不完整或有小错'},
                     {'label': 'incorrect', 'score': 0.0, 'description': '错误或未作答'}],
             requires_reference=True),
    ]


def builtin_by_id() -> Dict[str, Dict[str, Any]]:
    return {item['id']: item for item in _builtin()}


def check_template(body: JudgeBody) -> List[Dict[str, Any]]:
    """Raises on invalid templates; returns warnings."""
    problems = []
    if '{pred}' not in body.prompt_template:
        raise core.StudioError(400, 'judge.missing_pred', 'The prompt template must contain {pred}', {},
                               [core.detail('prompt_template', 'missing {pred}')])
    if body.score_type == 'pattern':
        if not 2 <= len(body.labels) <= 20:
            problems.append(core.detail('labels', 'a pattern judge needs 2-20 labels'))
        seen = set()
        for i, label in enumerate(body.labels):
            if label.label in seen:
                problems.append(core.detail(f'labels.{i}.label', f'label "{label.label}" appears twice'))
            seen.add(label.label)
    elif body.labels:
        problems.append(core.detail('labels', 'a numeric judge takes no labels'))
    if problems:
        raise core.invalid_request('The judge template is invalid', problems)
    warnings = []
    if body.requires_reference and '{gold}' not in body.prompt_template:
        warnings.append({'code': 'judge.missing_gold', 'message': 'requires_reference is set but the template has no '
                         '{gold}', 'params': {}})
    return warnings


def render_scale(labels: List[Dict[str, Any]]) -> str:
    return '\n'.join(f'- {item["label"]}：{item["description"]}' if item.get('description') else f'- {item["label"]}'
                     for item in labels)


def compiled_prompt(template: Dict[str, Any]) -> str:
    """The prompt template as EvalScope receives it (``{scale}`` already rendered)."""
    return template['prompt_template'].replace(SCALE, render_scale(template.get('labels') or []))


def contract(template: Dict[str, Any]) -> Dict[str, Any]:
    """``judge.contract`` for TaskConfig."""
    out = {'system_prompt': template.get('system_prompt'), 'prompt_template': compiled_prompt(template),
           'score_type': template['score_type']}
    if template['score_type'] == 'pattern':
        out['score_mapping'] = {item['label']: float(item['score']) for item in template['labels']}
    return out


def format_instruction(template: Dict[str, Any]) -> str:
    from evalscope.api.judge.contracts import OutputContract
    from evalscope.api.mixin.llm_judge_mixin import _correctness_model, _RatingVerdict
    if template['score_type'] == 'numeric':
        schema = _RatingVerdict
    else:
        schema = _correctness_model(tuple(sorted(item['label'] for item in template['labels'])))
    return OutputContract(schema_model=schema).instruction()


def render(template: Dict[str, Any], sample: Dict[str, str]) -> Dict[str, Any]:
    values = {'question': sample.get('question', 'Not provided'), 'pred': sample.get('pred', ''),
              'gold': sample.get('gold', '')}
    prompt = re.sub(r'\{(question|pred|gold)\}', lambda m: values[m.group(1)], compiled_prompt(template))
    instruction = format_instruction(template)
    return {'system_prompt': template.get('system_prompt'), 'prompt': prompt, 'format_instruction': instruction,
            'full_prompt': prompt + instruction}


def _to_api(value: Dict[str, Any]) -> Dict[str, Any]:
    return dict(value, builtin=value.get('builtin', False))


def list_judges() -> List[Dict[str, Any]]:
    return _builtin() + [_to_api(j) for j in _collection.list()]


def get(ident: str) -> Dict[str, Any]:
    builtins = builtin_by_id()
    if ident in builtins:
        return builtins[ident]
    if ident.startswith('builtin:'):
        raise core.not_found('judge template', ident)
    return _to_api(_collection.get(ident))


def exists(ident: str) -> bool:
    try:
        get(ident)
        return True
    except core.StudioError:
        return False


def create(body: JudgeBody) -> Dict[str, Any]:
    warnings = check_template(body)
    value = dict(body.model_dump(), id=core.new_id('jt_'))
    return dict(_to_api(_collection.create(value)), warnings=warnings)


def update(ident: str, body: JudgeUpdate) -> Dict[str, Any]:
    if ident.startswith('builtin:'):
        get(ident)
        raise core.builtin_readonly('judge template', ident)
    warnings = check_template(body)
    changes = body.model_dump(exclude={'revision'})
    return dict(_to_api(_collection.update(ident, changes, body.revision)), warnings=warnings)


def delete(ident: str) -> None:
    if ident.startswith('builtin:'):
        get(ident)
        raise core.builtin_readonly('judge template', ident)
    _collection.get(ident)
    from ..benchmarks import store
    used = core.references_to('judge', ident) + [
        f'custom:{b["name"]}' for b in store.list_benchmarks() if b['scoring'].get('judge_template_id') == ident]
    if used:
        raise core.in_use('judge template', ident, used)
    _collection.delete(ident)


def task_fragment(ident: str) -> Dict[str, Any]:
    """What a task's ``judge`` gets from a template (the core adds strategy and resolved models)."""
    template = get(ident)
    return {'contract': contract(template), 'repeats': template.get('repeats', 1),
            'aggregation': template.get('aggregation', 'mean'),
            'generation_config': template.get('generation_config') or {},
            'default_judge_model': template.get('default_judge_model')}
