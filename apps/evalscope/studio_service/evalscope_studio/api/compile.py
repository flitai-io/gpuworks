"""``POST /compile`` and ``POST /validate-yaml`` (api.md §5). HTTP 200 unless the body itself is malformed."""

import yaml

from ..context import current_ctx
from ..runner.compile import compile_spec, issue, make_patch, managed_fields
from ..schemas.spec import CompileRequest, CompileResponse, ValidateYamlRequest, ValidateYamlResponse
from ._bp import bp
from ._common import body, respond


@bp.route('/compile', methods=['POST'])
def compile_task_spec():
    req = body(CompileRequest)
    compiled = compile_spec(current_ctx(), req.spec.model_dump(mode='json'))
    return respond(compiled.response(), model=CompileResponse)


def _yaml_error(exc: yaml.YAMLError) -> dict:
    mark = getattr(exc, 'problem_mark', None)
    line = mark.line + 1 if mark is not None else None
    column = mark.column + 1 if mark is not None else None
    problem = getattr(exc, 'problem', None) or str(exc)
    return issue('spec.yaml_syntax', f'YAML syntax error: {problem}', None, line=line, column=column)


@bp.route('/validate-yaml', methods=['POST'])
def validate_yaml():
    req = body(ValidateYamlRequest)
    ctx = current_ctx()
    spec = req.spec.model_dump(mode='json')
    try:
        edited = yaml.safe_load(req.task_config_yaml)
    except yaml.YAMLError as exc:
        return respond({'ok': False, 'errors': [_yaml_error(exc)]}, model=ValidateYamlResponse)
    if edited is None:
        edited = {}
    if not isinstance(edited, dict):
        return respond({'ok': False, 'errors': [issue('spec.yaml_syntax', 'The YAML must be a mapping of TaskConfig fields',
                                                      None, line=1, column=1)]}, model=ValidateYamlResponse)
    managed = managed_fields(edited)
    if managed:
        return respond({'ok': False, 'errors': [issue('spec.managed_field', f'{name} is managed by the studio', name,
                                                      field=name) for name in managed]}, model=ValidateYamlResponse)
    base = compile_spec(ctx, {**spec, 'task_config_overrides': {}}, check_offline=False)
    overrides = make_patch(base.task_config, edited)
    compiled = compile_spec(ctx, {**spec, 'task_config_overrides': overrides})
    return respond({'ok': compiled.ok, 'task_config_overrides': overrides, 'compile': compiled.response(),
                    'errors': compiled.errors}, model=ValidateYamlResponse)
