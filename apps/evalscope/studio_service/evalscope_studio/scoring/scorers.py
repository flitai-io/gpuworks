"""Python scoring functions: ``<library>/scorers/<name>/{scorer.json,scorer.py}`` (api.md §10.3)."""

import ast
import os
import shutil
import tempfile
from typing import Any, Dict, List, Optional

from pydantic import BaseModel, ConfigDict, Field

from .. import _compat as core
from . import catalog

MAX_CODE_BYTES = 256 * 1024
MAX_TEST_ROWS = 200

DEFAULT_CODE = '''def score(sample, prediction, extracted, reference):
    """sample: the whole source row (custom benchmarks) or {} (built-in benchmarks);
    prediction: raw model output; extracted: answer after extraction; reference: reference answer
    (an option letter for multiple choice). Return 0-1, a bool, or
    {"score": 0-1, "reason": "...", "extra": {"<catalogued metric>": number}}. Raising excludes the sample."""
    return str(extracted).strip().lower() == str(reference).strip().lower()
'''


class Example(BaseModel):
    model_config = ConfigDict(extra='forbid')
    sample: Dict[str, Any] = Field(default_factory=dict)
    prediction: str = ''
    extracted: Optional[str] = None
    reference: Any = None


class ScorerBody(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str
    description: str = ''
    report_metric: str = 'accuracy'
    code: str
    examples: List[Example] = Field(default_factory=list, max_length=MAX_TEST_ROWS)


class ScorerUpdate(BaseModel):
    model_config = ConfigDict(extra='forbid')
    revision: int
    description: str = ''
    report_metric: str = 'accuracy'
    code: str
    examples: List[Example] = Field(default_factory=list, max_length=MAX_TEST_ROWS)


class FromTask(BaseModel):
    model_config = ConfigDict(extra='forbid')
    task_id: str
    benchmark: str
    subset: Optional[str] = None
    limit: int = Field(default=20, ge=1, le=MAX_TEST_ROWS)
    only_wrong: bool = False


class ScorerTest(BaseModel):
    model_config = ConfigDict(extra='forbid')
    code: str
    rows: Optional[List[Example]] = Field(default=None, max_length=MAX_TEST_ROWS)
    from_task: Optional[FromTask] = None


def root() -> str:
    path = os.path.join(core.library_dir(), 'scorers')
    os.makedirs(path, exist_ok=True)
    return path


def _dir(name: str) -> str:
    if not core.NAME_RE.match(name or ''):
        raise core.not_found('scorer', name)
    path = core.safe_child(root(), name)
    if not os.path.isfile(os.path.join(path, 'scorer.json')):
        raise core.not_found('scorer', name)
    return path


def check_code(code: str) -> None:
    if len(code.encode('utf-8')) > MAX_CODE_BYTES:
        raise core.StudioError(413, 'studio.too_large', f'scorer.py is larger than {MAX_CODE_BYTES} bytes',
                               {'limit_bytes': MAX_CODE_BYTES})
    try:
        tree = ast.parse(code, filename='scorer.py')
        compile(tree, 'scorer.py', 'exec')
    except SyntaxError as exc:
        raise core.StudioError(400, 'scorer.invalid_code', f'Syntax error: {exc.msg}', {'line': exc.lineno},
                               [core.detail('code', exc.msg, 'scorer.py', exc.lineno)]) from None
    fns = [n for n in tree.body if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef)) and n.name == 'score']
    if not fns:
        raise core.StudioError(400, 'scorer.invalid_code', 'scorer.py must define a top-level function score', {},
                               [core.detail('code', 'no top-level def score(...)', 'scorer.py', None)])
    fn = fns[-1]
    params = fn.args.posonlyargs + fn.args.args
    if isinstance(fn, ast.AsyncFunctionDef) or len(params) != 4 or fn.args.vararg or fn.args.kwonlyargs:
        raise core.StudioError(400, 'scorer.invalid_code',
                               'score must be a plain function of (sample, prediction, extracted, reference)', {},
                               [core.detail('code', 'score must take exactly 4 parameters', 'scorer.py', fn.lineno)])


def _check_metric(metric: str) -> None:
    if metric not in catalog.report_names():
        raise core.invalid_request(f'report_metric must be one of {", ".join(catalog.report_names())}',
                                   [core.detail('report_metric', 'not a catalogued report metric')])


def _used_by(name: str) -> Dict[str, List[str]]:
    from ..benchmarks import store
    benchmarks = [b['name'] for b in store.list_benchmarks() if b['scoring'].get('scorer') == name]
    templates = [i for i in core.references_to('scorer', name) if i.startswith('tp_')]
    return {'benchmarks': benchmarks, 'templates': templates}


def _to_api(meta: Dict[str, Any], code: Optional[str], with_used_by: bool = True) -> Dict[str, Any]:
    out = {'name': meta['name'], 'description': meta.get('description', ''), 'report_metric': meta['report_metric']}
    if code is not None:
        out['code'] = code
    out['examples'] = meta.get('examples', [])
    if with_used_by:
        out['used_by'] = _used_by(meta['name'])
    out.update({'revision': meta['revision'], 'created_at': meta['created_at'], 'updated_at': meta['updated_at']})
    return out


def read(name: str) -> Dict[str, Any]:
    return core.read_json(os.path.join(_dir(name), 'scorer.json'))


def code_path(name: str) -> str:
    return os.path.join(_dir(name), 'scorer.py')


def get(name: str) -> Dict[str, Any]:
    path = _dir(name)
    with open(os.path.join(path, 'scorer.py'), encoding='utf-8') as f:
        code = f.read()
    return _to_api(read(name), code)


def list_scorers() -> List[Dict[str, Any]]:
    out = []
    for entry in sorted(os.listdir(root())):
        if core.NAME_RE.match(entry) and os.path.isfile(os.path.join(root(), entry, 'scorer.json')):
            out.append(_to_api(read(entry), None))
    return out


def create(body: ScorerBody) -> Dict[str, Any]:
    name = core.validate_name(body.name, 'scorer name')
    _check_metric(body.report_metric)
    check_code(body.code)
    if os.path.lexists(os.path.join(root(), name)):
        raise core.StudioError(409, 'studio.already_exists', f'Scorer {name} already exists',
                               {'kind': 'scorer', 'id': name})
    now = core.now_iso()
    meta = {'name': name, 'description': body.description, 'report_metric': body.report_metric,
            'examples': [e.model_dump() for e in body.examples], 'revision': 1, 'created_at': now, 'updated_at': now}
    staging = tempfile.mkdtemp(prefix='.new-', dir=root())
    try:
        core.write_text_atomic(os.path.join(staging, 'scorer.py'), body.code)
        core.write_json_atomic(os.path.join(staging, 'scorer.json'), meta)
        os.rename(staging, os.path.join(root(), name))
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise
    return _to_api(meta, body.code)


def update(name: str, body: ScorerUpdate) -> Dict[str, Any]:
    path = _dir(name)
    meta = read(name)
    core.check_revision(meta, body.revision)
    _check_metric(body.report_metric)
    check_code(body.code)
    meta = dict(meta, description=body.description, report_metric=body.report_metric,
                examples=[e.model_dump() for e in body.examples], revision=meta['revision'] + 1,
                updated_at=core.now_iso())
    core.write_text_atomic(os.path.join(path, 'scorer.py'), body.code)
    core.write_json_atomic(os.path.join(path, 'scorer.json'), meta)
    return _to_api(meta, body.code)


def delete(name: str) -> None:
    path = _dir(name)
    used = _used_by(name)
    refs = core.references_to('scorer', name) + [f'custom:{b}' for b in used['benchmarks']]
    if refs:
        raise core.in_use('scorer', name, sorted(set(refs)))
    trash = tempfile.mkdtemp(prefix='.del-', dir=root())
    os.replace(path, os.path.join(trash, name))
    shutil.rmtree(trash, ignore_errors=True)


def test_rows(body: ScorerTest) -> List[Dict[str, Any]]:
    if (body.rows is None) == (body.from_task is None):
        raise core.invalid_request('Give exactly one of rows and from_task',
                                   [core.detail('rows', 'rows or from_task, not both and not neither')])
    if body.rows is not None:
        return [r.model_dump() for r in body.rows]
    from ..results import samples
    ft = body.from_task
    return samples.scorer_rows(ft.task_id, ft.benchmark, ft.subset, ft.limit, ft.only_wrong)


def run_test(body: ScorerTest) -> Dict[str, Any]:
    from .sandbox import dry_run
    if len(body.code.encode('utf-8')) > MAX_CODE_BYTES:
        raise core.StudioError(413, 'studio.too_large', f'scorer.py is larger than {MAX_CODE_BYTES} bytes',
                               {'limit_bytes': MAX_CODE_BYTES})
    rows = test_rows(body)
    result = dry_run(body.code, rows, core.scorer_timeout())
    # Rows taken from a task are shown next to their results (the client sent no rows of its own).
    result['rows'] = rows if body.from_task is not None else None
    return result
