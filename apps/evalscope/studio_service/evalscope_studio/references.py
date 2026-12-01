"""Who uses a library object (409 ``studio.in_use`` on delete, api.md §0.2).

An object is in use while a template/draft references it or a task in a state that may still
read the library (queued, starting, running, stopping; design.md §7). Finished and interrupted
tasks run from the snapshot taken at creation (``studio_snapshot/``) and do not count.
"""

from typing import Any, Dict, Iterable, List, Set, Tuple

Ref = Tuple[str, str]  # (kind, id): kind in endpoint | benchmark | scorer | judge | extractor | suite

#: Task states during which the task may still read library objects (design.md §7).
UNFINISHED_STATES = ('queued', 'starting', 'running', 'stopping')


def _model_refs(ref: Any) -> Set[Ref]:
    if isinstance(ref, dict) and ref.get('source') == 'endpoint' and ref.get('endpoint_id'):
        return {('endpoint', ref['endpoint_id'])}
    return set()


def _benchmark_refs(items: Any) -> Set[Ref]:
    out: Set[Ref] = set()
    for item in items or []:
        ref = item.get('ref') if isinstance(item, dict) else None
        if isinstance(ref, str) and ref.startswith('custom:'):
            out.add(('benchmark', ref[len('custom:'):]))
    return out


def spec_refs(spec: Dict[str, Any]) -> Set[Ref]:
    """Library objects a StudioTaskSpec references (built-ins excluded)."""
    spec = spec or {}
    out = _model_refs(spec.get('model')) | _benchmark_refs(spec.get('benchmarks'))
    if isinstance(spec.get('suite_id'), str) and spec['suite_id'].startswith('su_'):
        out.add(('suite', spec['suite_id']))
    scoring = spec.get('scoring') or {}
    judge = scoring.get('judge') or {}
    if isinstance(judge, dict):
        if isinstance(judge.get('template_id'), str) and judge['template_id'].startswith('jt_'):
            out.add(('judge', judge['template_id']))
        out |= _model_refs(judge.get('model'))
    for item in (scoring.get('per_benchmark') or {}).values():
        if not isinstance(item, dict):
            continue
        if isinstance(item.get('extractor_id'), str) and item['extractor_id'].startswith('ex_'):
            out.add(('extractor', item['extractor_id']))
        if isinstance(item.get('scorer'), str) and item['scorer']:
            out.add(('scorer', item['scorer']))
    return {r for r in out if not r[1].startswith('builtin:')}


def template_refs(template: Dict[str, Any]) -> Set[Ref]:
    out = spec_refs(template.get('spec') or {})
    batch = template.get('batch') or {}
    for model in batch.get('models') or []:
        out |= _model_refs(model)
    for suite_id in batch.get('suite_ids') or []:
        if isinstance(suite_id, str) and suite_id.startswith('su_'):
            out.add(('suite', suite_id))
    for items in batch.get('benchmark_sets') or []:
        out |= _benchmark_refs(items)
    return out


def used_by(ctx, kind: str, object_id: str, extra: Iterable[Tuple[str, Set[Ref]]] = ()) -> List[str]:
    """Ids of templates/drafts and unfinished tasks referencing ``(kind, object_id)``.

    *extra*: additional ``(owner_id, refs)`` pairs a caller knows about (e.g. suites that list a
    custom benchmark).
    """
    target = (kind, object_id)
    users: List[str] = []
    for template in ctx.library.templates.list():
        if target in template_refs(template):
            users.append(template['id'])
    if ctx.tasks is not None:
        for record in ctx.tasks.records():
            if record.get('state') in UNFINISHED_STATES and target in spec_refs(record.get('spec') or {}):
                users.append(record['task_id'])
    for owner, refs in extra:
        if target in refs:
            users.append(owner)
    return sorted(set(users))
