"""Custom benchmarks on disk: ``<library>/benchmarks/<name>/{spec.json,source/,data/,data.meta.json}``."""

import hashlib
import json
import os
import shutil
import tempfile
from typing import Any, Dict, List, Optional, Tuple

from pydantic import BaseModel, ConfigDict, Field

from .. import _compat as core
from .mapping import (MAX_SUBSETS, Kind, Mapping, PromptConfig, build_records, mapping_problems, public_record)
from .readers import ColumnStats, FileProblem, data_format, iter_rows
from ..scoring.structured import StructuredOutput
from ..scoring.tool_match import ToolMatchOptions

MAX_REPORTED_ERRORS = 50
MAX_STORED_ERRORS = 1000
REGISTRY_PREFIX = 'studio_'


class BenchmarkScoring(BaseModel):
    model_config = ConfigDict(extra='forbid')
    extractor_id: Optional[str] = None
    metrics: List[str] = Field(default_factory=list)
    scorer: Optional[str] = None
    judge_template_id: Optional[str] = None
    #: qa/mcq: JSON output (constrained decoding, lenient parsing, optional JSON scorer), api.md §13
    structured: Optional[StructuredOutput] = None
    #: tool_call: request tool_choice and how calls are matched, api.md §13
    tool_call: Optional[ToolMatchOptions] = None


def scoring_dump(scoring: BenchmarkScoring) -> Dict[str, Any]:
    """The stored ``scoring``: ``structured``/``tool_call`` only when set (older benchmarks have neither)."""
    out = scoring.model_dump()
    for key in ('structured', 'tool_call'):
        if out.get(key) is None:
            out.pop(key, None)
    return out


class BenchmarkCreate(BaseModel):
    model_config = ConfigDict(extra='forbid')
    name: str
    display_name: Optional[str] = None
    description: str = ''
    kind: Kind
    upload_id: str
    mapping: Mapping
    prompt: PromptConfig = Field(default_factory=PromptConfig)
    scoring: BenchmarkScoring = Field(default_factory=BenchmarkScoring)


class BenchmarkUpdate(BaseModel):
    model_config = ConfigDict(extra='forbid')
    revision: int
    display_name: Optional[str] = None
    description: Optional[str] = None
    kind: Optional[Kind] = None
    mapping: Optional[Mapping] = None
    prompt: Optional[PromptConfig] = None
    scoring: Optional[BenchmarkScoring] = None
    upload_id: Optional[str] = None
    remove_files: List[str] = Field(default_factory=list)


def registry_name(name: str) -> str:
    return REGISTRY_PREFIX + name


def root() -> str:
    path = os.path.join(core.library_dir(), 'benchmarks')
    os.makedirs(path, exist_ok=True)
    return path


def bench_dir(name: str) -> str:
    if not core.NAME_RE.match(name or ''):
        raise core.not_found('benchmark', name)
    path = core.safe_child(root(), name)
    if not os.path.isfile(os.path.join(path, 'spec.json')):
        raise core.not_found('benchmark', name)
    return path


def _sha256(path: str) -> str:
    digest = hashlib.sha256()
    with open(path, 'rb') as f:
        for chunk in iter(lambda: f.read(1024 * 1024), b''):
            digest.update(chunk)
    return digest.hexdigest()


def column_stats(files: List[Tuple[str, str]]) -> List[Dict[str, Any]]:
    """Columns of *files* (``[(name, path)]``) in the upload's ``columns`` shape (api.md §9.1)."""
    stats = ColumnStats()
    for name, path in files:
        try:
            for _, row, error in iter_rows(path, data_format(name)):
                if row is not None:
                    stats.add(row)
        except FileProblem:
            continue
    return stats.result()


def _columns(files: List[Tuple[str, str]]) -> List[str]:
    return [c['name'] for c in column_stats(files)]


def source_files(name: str) -> List[Tuple[str, str]]:
    """``[(file name, path)]`` of a saved benchmark's source files, sorted by name."""
    source_dir = os.path.join(bench_dir(name), 'source')
    return [(n, os.path.join(source_dir, n)) for n in sorted(os.listdir(source_dir)) if not n.startswith('.')]


def compute(kind: str, mapping: Mapping, prompt: PromptConfig, files: List[Tuple[str, str]]) -> Dict[str, Any]:
    """Map every row; raises ``benchmark.mapping_invalid`` / ``too_many_subsets`` for spec-level problems."""
    problems = mapping_problems(kind, mapping, prompt, _columns(files))
    if problems:
        raise core.StudioError(400, 'benchmark.mapping_invalid', 'The field mapping does not fit the data', {},
                               problems)
    sources, file_errors = [], []
    for name, path in sorted(files):
        try:
            rows = list(iter_rows(path, data_format(name)))
        except FileProblem as exc:
            file_errors.append({'file': name, 'line': None, 'message': exc.message})
            rows = []
        sources.append((name, rows))
    records, errors, _ = build_records(kind, mapping, sources)
    errors = file_errors + errors
    subsets: Dict[str, int] = {}
    for rec in records:
        subsets[rec['subset']] = subsets.get(rec['subset'], 0) + 1
    if len(subsets) > MAX_SUBSETS:
        raise core.StudioError(400, 'benchmark.too_many_subsets', f'{len(subsets)} subsets; at most {MAX_SUBSETS}',
                               {'count': len(subsets), 'limit': MAX_SUBSETS})
    return {'records': records, 'errors': errors, 'subsets': dict(sorted(subsets.items()))}


def _write_data(path: str, result: Dict[str, Any], spec_revision: int, sources: Dict[str, Any]) -> Dict[str, Any]:
    data_new = tempfile.mkdtemp(prefix='.data-', dir=path)
    by_subset: Dict[str, List[Dict[str, Any]]] = {}
    for rec in result['records']:
        by_subset.setdefault(rec['subset'], []).append(rec)
    for subset, rows in by_subset.items():
        with open(os.path.join(data_new, subset + '.jsonl'), 'w', encoding='utf-8') as f:
            for rec in rows:
                f.write(json.dumps(rec, ensure_ascii=False) + '\n')
    data = os.path.join(path, 'data')
    old = None
    if os.path.isdir(data):
        old = data + '.old'
        shutil.rmtree(old, ignore_errors=True)
        os.replace(data, old)
    os.replace(data_new, data)
    if old:
        shutil.rmtree(old, ignore_errors=True)
    meta = {'ok': not result['errors'] and bool(result['records']), 'spec_revision': spec_revision,
            'subsets': result['subsets'], 'error_count': len(result['errors']),
            'errors': result['errors'][:MAX_STORED_ERRORS], 'built_at': core.now_iso(), 'sources': sources}
    if not result['records'] and not result['errors']:
        meta['errors'] = [{'file': None, 'line': None, 'message': 'no rows'}]
        meta['error_count'] = 1
    core.write_json_atomic(os.path.join(path, 'data.meta.json'), meta)
    return meta


def _source_info(path: str, name: str, rows: int) -> Dict[str, Any]:
    return {'name': name, 'size_bytes': os.path.getsize(path), 'rows': rows, 'sha256': _sha256(path),
            'format': data_format(name)}


def _rows_per_file(result: Dict[str, Any]) -> Dict[str, int]:
    counts: Dict[str, int] = {}
    for rec in result['records']:
        counts[rec['source_file']] = counts.get(rec['source_file'], 0) + 1
    return counts


def _validate_scoring(kind: str, scoring: BenchmarkScoring) -> BenchmarkScoring:
    """Check the references; returns the scoring to store. A built-in metric naming the scorer's report
    metric (``accuracy`` next to a scorer reporting ``accuracy``) is dropped: the scorer replaces it,
    as in the compiled ``metric_list`` (``plugins.register.with_metric``)."""
    from ..scoring import catalog, extractors, judges, scorers
    problems = []
    if scoring.extractor_id and not extractors.exists(scoring.extractor_id):
        problems.append(core.detail('scoring.extractor_id', f'extractor {scoring.extractor_id} not found'))
    names = {m['name'] for m in catalog.metric_items() if kind in m['applies_to']}
    for i, metric in enumerate(scoring.metrics if kind != 'tool_call' else []):
        if metric not in names:
            problems.append(core.detail(f'scoring.metrics.{i}', f'metric {metric} is not available for {kind}'))
    if scoring.scorer:
        try:
            reported = catalog.canonical(scorers.get(scoring.scorer)['report_metric'])
            scoring = scoring.model_copy(update={
                'metrics': [m for m in scoring.metrics if catalog.canonical(m) != reported]})
        except core.StudioError:
            problems.append(core.detail('scoring.scorer', f'scorer {scoring.scorer} not found'))
    if scoring.judge_template_id and not judges.exists(scoring.judge_template_id):
        problems.append(core.detail('scoring.judge_template_id',
                                    f'judge template {scoring.judge_template_id} not found'))
    from ..plugins.structured import scoring_problems
    problems.extend(scoring_problems(kind, scoring))
    if problems:
        raise core.invalid_request('Unknown scoring references', problems)
    return scoring


def read_spec(name: str) -> Dict[str, Any]:
    return core.read_json(os.path.join(bench_dir(name), 'spec.json'))


def read_meta(name: str) -> Dict[str, Any]:
    return core.read_json(os.path.join(bench_dir(name), 'data.meta.json')) or {}


def to_api(spec: Dict[str, Any], meta: Dict[str, Any], summary: bool = False) -> Dict[str, Any]:
    out = {
        'name': spec['name'], 'registry_name': registry_name(spec['name']),
        'display_name': spec.get('display_name') or spec['name'], 'description': spec.get('description', ''),
        'kind': spec['kind'], 'files': list((meta.get('sources') or {}).values()),
        'mapping': spec['mapping'], 'prompt': spec['prompt'], 'scoring': spec['scoring'],
        'materialized': {'ok': bool(meta.get('ok')), 'spec_revision': meta.get('spec_revision'),
                         'subsets': meta.get('subsets', {}), 'error_count': meta.get('error_count', 0),
                         'errors': (meta.get('errors') or [])[:MAX_REPORTED_ERRORS], 'built_at': meta.get('built_at')},
        'created_at': spec['created_at'], 'updated_at': spec['updated_at'], 'revision': spec['revision'],
    }
    if summary:
        out.pop('mapping')
        out['materialized'].pop('errors')
    return out


def list_benchmarks(q: Optional[str] = None, kind: Optional[str] = None) -> List[Dict[str, Any]]:
    out = []
    for entry in sorted(os.listdir(root())):
        if entry.startswith('.') or not core.NAME_RE.match(entry):
            continue
        try:
            spec, meta = read_spec(entry), read_meta(entry)
        except core.StudioError:
            continue
        if kind and spec['kind'] != kind:
            continue
        if q and q.lower() not in (spec['name'] + ' ' + (spec.get('display_name') or '')).lower():
            continue
        out.append(to_api(spec, meta, summary=True))
    return out


def catalog_entries() -> List[Dict[str, Any]]:
    """Custom benchmarks as ``GET /catalog/benchmarks`` items (api.md §4)."""
    from ..scoring import scorers
    out = []
    for entry in sorted(os.listdir(root())):
        if entry.startswith('.') or not core.NAME_RE.match(entry):
            continue
        try:
            spec, meta = read_spec(entry), read_meta(entry)
        except core.StudioError:
            continue
        scoring = spec.get('scoring') or {}
        metrics = list(scoring.get('metrics') or [])
        if spec['kind'] == 'tool_call' or (scoring.get('structured') or {}).get('scorer'):
            metrics = ['accuracy']
        elif scoring.get('scorer'):
            try:
                from ..plugins.register import with_metric
                metrics = with_metric(metrics, scorers.read(scoring['scorer'])['report_metric'])
            except core.StudioError:
                pass
        subsets = meta.get('subsets') or {}
        no_reference = spec['kind'] == 'qa' and not (spec.get('mapping') or {}).get('reference')
        out.append({'ref': f'custom:{entry}', 'name': registry_name(entry),
                    'pretty_name': spec.get('display_name') or entry, 'kind': 'custom', 'category': 'llm',
                    'tags': ['Custom', {'mcq': 'MCQ', 'tool_call': 'FunctionCalling'}.get(spec['kind'], 'QA')]
                    + (['Structured'] if (scoring.get('structured') or {}).get('enabled') else []),
                    'subsets': list(subsets),
                    'total_samples': sum(subsets.values()), 'few_shot_num': 0,
                    'metrics': metrics or ['accuracy'], 'dataset_id': None, 'cached': True,
                    'requires': ['judge'] if (no_reference and not scoring.get('scorer') and not (
                        scoring.get('structured') or {}).get('scorer')) or scoring.get(
                        'judge_template_id') else [],
                    'judge_customizable': True,
                    'description': {'zh': spec.get('description') or '', 'en': spec.get('description') or ''}})
    return out


def get_benchmark(name: str) -> Dict[str, Any]:
    return _detail(name, read_spec(name), read_meta(name))


def _detail(name: str, spec: Dict[str, Any], meta: Dict[str, Any]) -> Dict[str, Any]:
    """The single-benchmark answer: ``to_api`` plus the source files' ``columns`` (for the mapping editor)."""
    return dict(to_api(spec, meta), columns=column_stats(source_files(name)))


def create_benchmark(body: BenchmarkCreate) -> Dict[str, Any]:
    from .uploads import discard_upload, upload_files
    name = core.validate_name(body.name, 'benchmark name')
    if os.path.lexists(os.path.join(root(), name)):
        raise core.StudioError(409, 'studio.already_exists', f'Benchmark {name} already exists',
                               {'kind': 'benchmark', 'id': name})
    scoring = _validate_scoring(body.kind, body.scoring)
    files = upload_files(body.upload_id)
    result = compute(body.kind, body.mapping, body.prompt, files)
    staging = tempfile.mkdtemp(prefix='.new-', dir=root())
    try:
        os.makedirs(os.path.join(staging, 'source'))
        rows = _rows_per_file(result)
        sources = {}
        for fname, path in files:
            target = os.path.join(staging, 'source', fname)
            shutil.copyfile(path, target)
            sources[fname] = _source_info(target, fname, rows.get(fname, 0))
        now = core.now_iso()
        spec = {'name': name, 'display_name': body.display_name or name, 'description': body.description,
                'kind': body.kind, 'mapping': body.mapping.model_dump(exclude_none=True),
                'prompt': body.prompt.model_dump(), 'scoring': scoring_dump(scoring),
                'created_at': now, 'updated_at': now, 'revision': 1}
        meta = _write_data(staging, result, 1, dict(sorted(sources.items())))
        core.write_json_atomic(os.path.join(staging, 'spec.json'), spec)
        os.rename(staging, os.path.join(root(), name))
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise
    discard_upload(body.upload_id)
    return _detail(name, spec, meta)


def update_benchmark(name: str, body: BenchmarkUpdate) -> Dict[str, Any]:
    from .uploads import discard_upload, upload_files
    path = bench_dir(name)
    spec = read_spec(name)
    core.check_revision(spec, body.revision)
    kind = body.kind or spec['kind']
    mapping = body.mapping or Mapping.model_validate(spec['mapping'])
    prompt = body.prompt or PromptConfig.model_validate(spec['prompt'])
    scoring = _validate_scoring(kind, body.scoring or BenchmarkScoring.model_validate(spec['scoring']))
    source_dir = os.path.join(path, 'source')
    current = dict(source_files(name))
    _drop_files(current, body.remove_files)
    added = upload_files(body.upload_id) if body.upload_id else []
    files = dict(current)
    files.update(dict(added))
    if not files:
        raise core.invalid_request('A benchmark needs at least one file', [core.detail('remove_files', 'nothing left')])
    result = compute(kind, mapping, prompt, sorted(files.items()))
    for fname in body.remove_files:
        os.unlink(os.path.join(source_dir, fname))
    for fname, src in added:
        tmp = os.path.join(source_dir, '.tmp-' + fname)
        shutil.copyfile(src, tmp)
        os.replace(tmp, os.path.join(source_dir, fname))
    rows = _rows_per_file(result)
    sources = {}
    for fname in sorted(files):
        sources[fname] = _source_info(os.path.join(source_dir, fname), fname, rows.get(fname, 0))
    changes = {'kind': kind, 'mapping': mapping.model_dump(exclude_none=True), 'prompt': prompt.model_dump(),
               'scoring': scoring_dump(scoring)}
    if body.display_name is not None:
        changes['display_name'] = body.display_name
    if body.description is not None:
        changes['description'] = body.description
    spec = dict(spec, **changes, revision=spec['revision'] + 1, updated_at=core.now_iso())
    meta = _write_data(path, result, spec['revision'], sources)
    core.write_json_atomic(os.path.join(path, 'spec.json'), spec)
    if body.upload_id:
        discard_upload(body.upload_id)
    return _detail(name, spec, meta)


def delete_benchmark(name: str) -> None:
    path = bench_dir(name)
    used = core.references_to('benchmark', name)
    if used:
        raise core.in_use('benchmark', name, used)
    trash = tempfile.mkdtemp(prefix='.del-', dir=root())
    os.replace(path, os.path.join(trash, name))
    shutil.rmtree(trash, ignore_errors=True)


def iter_records(name: str, subset: Optional[str] = None):
    data = os.path.join(bench_dir(name), 'data')
    if not os.path.isdir(data):
        return
    for entry in sorted(os.listdir(data)):
        if not entry.endswith('.jsonl') or (subset is not None and entry[:-6] != subset):
            continue
        with open(os.path.join(data, entry), encoding='utf-8') as f:
            for line in f:
                if line.strip():
                    yield json.loads(line)


def rows_page(name: str, subset: Optional[str], errors_only: bool, page: int, page_size: int) -> Dict[str, Any]:
    if errors_only:
        meta = read_meta(name)
        items = [{'line': e.get('line'), 'file': e.get('file'), 'record': None, 'error': e.get('message')}
                 for e in meta.get('errors') or []]
        total = meta.get('error_count', len(items))
        start = (page - 1) * page_size
        return {'items': items[start:start + page_size], 'page': page, 'page_size': page_size, 'total': total}
    start, items, total = (page - 1) * page_size, [], 0
    for rec in iter_records(name, subset):
        if start <= total < start + page_size:
            items.append({'line': rec['source_line'], 'file': rec['source_file'], 'record': public_record(rec),
                          'error': None})
        total += 1
    return {'items': items, 'page': page, 'page_size': page_size, 'total': total}


def source_file(name: str, fname: str) -> str:
    path = os.path.join(bench_dir(name), 'source')
    target = os.path.abspath(os.path.join(path, fname))
    if os.path.dirname(target) != os.path.abspath(path) or not os.path.isfile(target) or os.path.islink(target):
        raise core.not_found('file', fname)
    return target


def data_dir(name: str) -> str:
    return os.path.join(bench_dir(name), 'data')


def _drop_files(current: Dict[str, str], remove: List[str]) -> None:
    for i, fname in enumerate(remove):
        if fname not in current:
            raise core.invalid_request(f'File {fname} is not part of the benchmark',
                                       [core.detail(f'remove_files.{i}', 'not found')])
        current.pop(fname)


class PreviewRequest(BaseModel):
    model_config = ConfigDict(extra='forbid')
    upload_id: Optional[str] = None
    name: Optional[str] = None
    #: with ``name``: files of the saved benchmark left out of the preview (the editor's pending removals)
    remove_files: List[str] = Field(default_factory=list)
    kind: Kind
    mapping: Mapping
    prompt: PromptConfig = Field(default_factory=PromptConfig)
    limit: int = Field(default=5, ge=1, le=50)


def preview(body: PreviewRequest) -> Dict[str, Any]:
    """Map the given files without saving anything (api.md §9.1)."""
    from .mapping import rendered_messages
    from .uploads import upload_files
    if not body.upload_id and not body.name:
        raise core.invalid_request('Give upload_id or name',
                                   [core.detail('upload_id', 'upload_id or name is required')])
    if body.remove_files and not body.name:
        raise core.invalid_request('remove_files needs name',
                                   [core.detail('remove_files', 'only applies to a saved benchmark (name)')])
    files: Dict[str, str] = {}
    if body.name:
        files.update(source_files(body.name))
        _drop_files(files, body.remove_files)
    if body.upload_id:
        files.update(dict(upload_files(body.upload_id)))
    if not files:
        raise core.invalid_request('Nothing to preview', [core.detail('remove_files', 'nothing left')])
    result = compute(body.kind, body.mapping, body.prompt, sorted(files.items()))
    order = {n: i for i, n in enumerate(sorted(files))}
    rows = [((order.get(r['source_file'], 0), r['source_line']), {
        'line': r['source_line'], 'file': r['source_file'], 'ok': True, 'record': public_record(r),
        'rendered_messages': rendered_messages(body.kind, r, body.prompt), 'error': None}) for r in result['records']]
    rows += [((order.get(e['file'], 0), e['line'] or 0), {
        'line': e['line'], 'file': e['file'], 'ok': False, 'record': None, 'rendered_messages': None,
        'error': e['message']}) for e in result['errors']]
    rows.sort(key=lambda item: item[0])
    return {'rows': [r for _, r in rows[:body.limit]], 'subsets': result['subsets'],
            'total_rows': len(result['records']) + len(result['errors']), 'error_count': len(result['errors']),
            'errors': result['errors'][:MAX_REPORTED_ERRORS]}
