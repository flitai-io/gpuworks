"""What the preview routes do: create/inspect sets, page questions, start and read length reports."""

import heapq
import json
import os
import random
import tempfile
import threading
from typing import Any, Dict, List, Optional, Tuple

from .. import errors
from . import cache, stats, units as units_mod
from .jobs import Job, JobManager
from .tokenizers import tokenizer_candidates

RENDER_TARGET = 'evalscope_studio.preview.render:run'
LENGTHS_TARGET = 'evalscope_studio.preview.tokenizers:run'
LONGEST = 10

_ctx_lock = threading.Lock()


# ---------------------------------------------------------------------------
# per-app state
# ---------------------------------------------------------------------------


class PreviewState:
    def __init__(self, ctx):
        self.lib = ctx.library
        self.failed: Dict[str, str] = {}  # unit key -> render error
        self.jobs = JobManager(on_finish=self._finished)

    def _finished(self, job: Job) -> None:
        if job.kind != 'render':
            return
        result = job.result or {}
        for err in result.get('errors') or []:
            self.failed[err['key']] = err['message']
        if job.state == 'failed':
            message = (job.error or {}).get('message') or 'render failed'
            for key in job.units:
                if not cache.unit_ready(self.lib, key):
                    self.failed[key] = message
        active = set(self.jobs.active_units())
        cache.prune(self.lib, keep=active | set(job.units))


def state_of(ctx) -> PreviewState:
    with _ctx_lock:
        return ctx.cache('preview', lambda: PreviewState(ctx))


def _set_or_404(ctx, set_id: str) -> Dict[str, Any]:
    doc = cache.read_set(ctx.library, set_id) if set_id.startswith('pv_') and set_id[3:].isalnum() else None
    if doc is None:
        raise errors.not_found('preview', set_id)
    return doc


# ---------------------------------------------------------------------------
# sets
# ---------------------------------------------------------------------------


def _unit_view(ctx, unit: Dict[str, Any], state: str, error: Optional[str] = None) -> Dict[str, Any]:
    view = {'unit': unit['key'], 'ref': unit['ref'], 'dataset': unit['dataset'], 'label': unit['label'],
            'state': state, 'total': None, 'subsets': [], 'exact': None, 'inexact_reason': None,
            'dataset_id': unit.get('dataset_id'), 'error': error}
    index = cache.read_index(ctx.library, unit['key']) if state == 'ready' else None
    if index is not None:
        view.update(total=index['total'], exact=index['exact'], inexact_reason=index.get('inexact_reason'),
                    subsets=[{'name': s['name'], 'count': s['count']} for s in index['subsets']])
    return view


def _states(ctx, doc: Dict[str, Any]) -> Dict[str, Tuple[str, Optional[str]]]:
    st = state_of(ctx)
    active = st.jobs.active_units()
    out: Dict[str, Tuple[str, Optional[str]]] = {}
    unresolved = []
    for unit in doc['units']:
        key = unit['key']
        if cache.unit_ready(ctx.library, key):
            out[key] = ('ready', None)
        elif key in active:
            out[key] = ('rendering', None)
        elif key in st.failed:
            out[key] = ('failed', st.failed[key])
        else:
            unresolved.append(unit)
    missing = units_mod.missing_datasets(doc, unresolved) if unresolved else {}
    for unit in unresolved:
        out[unit['key']] = ('needs_download', None) if unit['key'] in missing else ('pending', None)
    return out


def _set_state(unit_states: List[str]) -> str:
    if all(s == 'ready' for s in unit_states):
        return 'ready'
    if any(s in ('rendering', 'pending') for s in unit_states):
        return 'rendering'
    if any(s == 'offline' for s in unit_states):
        return 'offline'
    if any(s == 'needs_download' for s in unit_states):
        return 'needs_download'
    if all(s == 'failed' for s in unit_states):
        return 'failed'
    return 'partial'


def set_view(ctx, doc: Dict[str, Any], offline: Optional[str] = None, offline_units=()) -> Dict[str, Any]:
    st = state_of(ctx)
    states = _states(ctx, doc)
    views = []
    for unit in doc['units']:
        state, error = states[unit['key']]
        if unit['key'] in offline_units and state == 'needs_download':
            state = 'offline'
        views.append(_unit_view(ctx, unit, state, error))
    missing = [{'benchmark': u['dataset'], 'dataset_id': u['dataset_id'] or '',
                'command': units_mod.download_command(u['dataset_id'] or u['dataset'])}
               for u, v in zip(doc['units'], views) if v['state'] in ('needs_download', 'offline')]
    jobs = st.jobs.jobs_for_units([u['key'] for u in doc['units']], 'render')
    active = [j for j in jobs if j.active]
    job = (active or jobs or [None])[-1]
    return {'id': doc['id'], 'state': _set_state([v['state'] for v in views]), 'limit': doc.get('limit'),
            'total': sum(v['total'] or 0 for v in views), 'units': views, 'job': job.view() if job else None,
            'missing': missing, 'offline_message': offline, 'model': doc.get('model'),
            'max_tokens': doc.get('max_tokens')}


def _start_render(ctx, doc: Dict[str, Any], todo: List[Dict[str, Any]]) -> Job:
    st = state_of(ctx)
    for unit in todo:
        st.failed.pop(unit['key'], None)
    os.makedirs(cache.units_dir(ctx.library), exist_ok=True)
    cleanup: List[str] = []
    snapshot_dir = None
    if any(u.get('custom') for u in todo):
        snapshot_dir = tempfile.mkdtemp(prefix='studio-preview-snapshot-')
        cleanup.append(snapshot_dir)
        target = os.path.join(snapshot_dir, 'snapshot')
        ctx.provider.build_snapshot(units_mod.custom_snapshot_spec(todo), target)
        snapshot_dir = target
    tc = dict(doc['task_config'])
    tc['datasets'] = [u['dataset'] for u in todo]
    payload = {'task_config': tc, 'snapshot_dir': snapshot_dir,
               'plugin_loader': getattr(ctx.provider, 'CHILD_LOADER', None),
               'units': [{'key': u['key'], 'dataset': u['dataset'], 'path': cache.unit_dir(ctx.library, u['key'])}
                         for u in todo]}
    keys = sorted(u['key'] for u in todo)
    return st.jobs.submit('render', 'render:' + ','.join(keys), RENDER_TARGET, payload, keys, cleanup=cleanup)


def create(ctx, spec: Dict[str, Any], download: bool) -> Dict[str, Any]:
    doc = units_mod.build_set(ctx, spec)
    cache.write_set(ctx.library, doc)
    states = _states(ctx, doc)
    for unit in doc['units']:
        if states[unit['key']][0] == 'ready':
            cache.touch(ctx.library, unit['key'])
    todo = [u for u in doc['units'] if states[u['key']][0] in ('pending', 'failed')]
    want_download = [u for u in doc['units'] if states[u['key']][0] == 'needs_download']
    offline = None
    offline_units: List[str] = []
    if download and want_download:
        offline = units_mod.offline_message(doc, want_download)
        if offline:
            offline_units = [u['key'] for u in want_download]
        else:
            todo += want_download
    if todo:
        _start_render(ctx, doc, todo)
    return set_view(ctx, doc, offline, offline_units)


def get(ctx, set_id: str) -> Dict[str, Any]:
    return set_view(ctx, _set_or_404(ctx, set_id))


# ---------------------------------------------------------------------------
# samples
# ---------------------------------------------------------------------------


def _counts(ctx, unit_key: str, report: Optional[Dict[str, Any]]) -> Optional[List[int]]:
    if not report or not report.get('resolved'):
        return None
    doc = cache.read_counts(ctx.library, unit_key, report['resolved']['fingerprint_hash'])
    return doc['counts'] if doc else None


def samples(ctx, set_id: str, unit: Optional[str], subset: Optional[str], q: Optional[str], order: str,
            seed: Optional[int], page: int, size: int, lengths: Optional[str]) -> Dict[str, Any]:
    doc = _set_or_404(ctx, set_id)
    report = _report_doc(ctx, set_id, lengths) if lengths else None
    candidates: List[Tuple[str, int]] = []
    weights: Dict[Tuple[str, int], int] = {}
    by_key = {u['key']: u for u in doc['units']}
    if unit and unit not in by_key:
        raise errors.invalid_request('Unknown unit', [errors.detail('unit', 'not a unit of this preview')])
    needle = (q or '').strip().lower()
    escaped = json.dumps(needle, ensure_ascii=False)[1:-1] if needle else ''
    for u in doc['units']:
        if unit and u['key'] != unit:
            continue
        index = cache.read_index(ctx.library, u['key'])
        if index is None:
            continue
        ranges = [s for s in index['subsets'] if not subset or s['name'] == subset]
        allowed = set()
        for s in ranges:
            allowed.update(range(s['start'], s['start'] + s['count']))
        if needle:
            hits = [i for i, line in cache.scan_lines(ctx.library, u['key'])
                    if i in allowed and (needle in line.lower() or escaped in line.lower())]
        else:
            hits = sorted(allowed)
        candidates.extend((u['key'], i) for i in hits)
        if order == 'longest':
            counts = _counts(ctx, u['key'], report) or index['chars']
            weights.update({(u['key'], i): counts[i] for i in hits})
    if order == 'random':
        seed = seed if seed is not None else random.randrange(1, 1_000_000)
        random.Random(seed).shuffle(candidates)
    elif order == 'longest':
        candidates.sort(key=lambda c: -weights.get(c, 0))
    start = (page - 1) * size
    chosen = candidates[start:start + size]
    wanted: Dict[str, List[int]] = {}
    for key, i in chosen:
        wanted.setdefault(key, []).append(i)
    rows = {key: cache.read_lines(ctx.library, key, positions) for key, positions in wanted.items()}
    counts = {key: _counts(ctx, key, report) for key in wanted}
    items = []
    for key, i in chosen:
        row = rows[key].get(i)
        if row is None:
            continue
        c = counts.get(key)
        items.append({'unit': key, 'ref': by_key[key]['ref'], 'subset': row['subset'], 'index': row['index'],
                      'id': row.get('id'), 'messages': row['messages'], 'tools': row.get('tools'),
                      'target': row.get('target'), 'choices': row.get('choices'), 'chars': row['chars'],
                      'tokens': c[i] if c and i < len(c) else None})
    return {'items': items, 'page': page, 'page_size': size, 'total': len(candidates), 'order': order,
            'seed': seed if order == 'random' else None}


# ---------------------------------------------------------------------------
# lengths
# ---------------------------------------------------------------------------


def _report_key(set_id: str, request: Dict[str, Any]) -> str:
    return 'pl_' + units_mod._hash({'set': set_id, **request})


def _report_doc(ctx, set_id: str, key: str) -> Optional[Dict[str, Any]]:
    if not (key.startswith('pl_') and key[3:].isalnum()):
        raise errors.not_found('length_report', key)
    doc = cache.read_report(ctx.library, key)
    return doc if doc and doc.get('set_id') == set_id else None


def _report_complete(ctx, doc: Dict[str, Any], report: Dict[str, Any]) -> bool:
    fph = (report.get('resolved') or {}).get('fingerprint_hash')
    return bool(fph) and all(cache.read_counts(ctx.library, u['key'], fph) for u in doc['units'])


def _tokenizer_downloads_allowed() -> bool:
    """Whether a missing local tokenizer may be fetched from a hub. Offline mode "auto" asks the same
    reachability probe the dataset check uses (cached briefly), so an air-gapped node estimates at once
    instead of waiting out the hub's connection retries (about a minute per tokenizer)."""
    from evalscope.service.utils import dataset_cache

    mode = dataset_cache.offline_mode()
    if mode == 'always':
        return False
    if mode == 'auto':
        return dataset_cache.hub_reachable()
    return True

def start_lengths(ctx, set_id: str, req: Dict[str, Any], fields_set) -> Dict[str, Any]:
    from evalscope.service.utils import dataset_cache

    from .. import endpoint_service

    doc = _set_or_404(ctx, set_id)
    states = _states(ctx, doc)
    not_ready = [u['ref'] for u in doc['units'] if states[u['key']][0] != 'ready']
    if not_ready:
        raise errors.StudioError(409, 'preview.not_ready', 'Render the questions first', {'refs': not_ready})
    model = req.get('model') if 'model' in fields_set else doc.get('model')
    kwargs = req.get('chat_template_kwargs')
    if kwargs is None:
        kwargs = doc.get('chat_template_kwargs') or {}
    request = {'mode': req.get('mode') or 'auto', 'model': model, 'tokenizer_id': req.get('tokenizer_id') or None,
               'chat_template_kwargs': kwargs}
    key = _report_key(set_id, request)
    st = state_of(ctx)
    report = cache.read_report(ctx.library, key)
    if report and not req.get('refresh') and _report_complete(ctx, doc, report):
        return lengths_view(ctx, set_id, key)
    endpoint, endpoint_error = None, None
    if model:  # also for local/estimate counts: the server's context length
        try:
            creds = endpoint_service.resolve(ctx.library, model)
            endpoint = {'api_url': creds.api_url, 'api_key': creds.api_key, 'headers': creds.headers,
                        'model': model['model']}
        except errors.StudioError as exc:
            endpoint_error = exc.code
    payload = {'mode': request['mode'], 'endpoint': endpoint, 'endpoint_error': endpoint_error,
               'tokenizer_ids': tokenizer_candidates(request['tokenizer_id'], (model or {}).get('model')),
               'allow_download': _tokenizer_downloads_allowed(),
               'tokenizer_cache_dir': cache.tokenizer_cache_dir(ctx.library),
               'chat_template_kwargs': kwargs,
               'units': [{'key': u['key'], 'path': cache.unit_dir(ctx.library, u['key']),
                          'total': cache.read_index(ctx.library, u['key'])['total']} for u in doc['units']],
               'report_path': cache.report_path(ctx.library, key),
               'report': {'key': key, 'set_id': set_id, 'request': request}}
    st.jobs.submit('lengths', key, LENGTHS_TARGET, payload, [u['key'] for u in doc['units']])
    return lengths_view(ctx, set_id, key)


def _group(label, values_chars, values_tokens, context, budget, **extra) -> Dict[str, Any]:
    return {'label': label, 'count': len(values_chars), 'chars': stats.summary(values_chars),
            'tokens': stats.summary(values_tokens) if values_tokens is not None else None,
            'over_context': stats.over(values_tokens, context) if values_tokens is not None else None,
            'over_budget': stats.over(values_tokens, budget) if values_tokens is not None else None, **extra}


def lengths_view(ctx, set_id: str, key: str, context_length: Optional[int] = None, max_tokens: Optional[int] = None,
                 bins: int = 30, unit: Optional[str] = None, subset: Optional[str] = None) -> Dict[str, Any]:
    doc = _set_or_404(ctx, set_id)
    report = _report_doc(ctx, set_id, key)
    job = state_of(ctx).jobs.latest_for_key(key)
    base = {'set_id': set_id, 'key': key, 'job': job.view() if job else None, 'error': None, 'tokenizer': None,
            'context': {'length': context_length, 'source': 'user' if context_length else None},
            'max_tokens': max_tokens or doc.get('max_tokens'), 'overall': None, 'groups': [], 'histogram': None,
            'longest': []}
    if job is not None and job.active:
        return {**base, 'state': 'running'}
    if report is None or not _report_complete(ctx, doc, report):
        if job is not None and job.state == 'cancelled':
            return {**base, 'state': 'cancelled'}
        if job is not None and job.state == 'failed':
            return {**base, 'state': 'failed', 'error': job.error}
        raise errors.not_found('length_report', key)
    resolved = report['resolved']
    if not context_length and resolved.get('context_length'):
        base['context'] = {'length': resolved['context_length'], 'source': resolved.get('context_source')}
    context = base['context']['length']
    budget = context - base['max_tokens'] if context and base['max_tokens'] and context > base['max_tokens'] else None
    groups = []
    all_chars: List[int] = []
    all_tokens: List[int] = []
    hist_values: List[int] = []
    longest: List[Tuple[int, int, int, int]] = []  # (tokens, -unit position, -line, chars) of the longest
    for n_unit, u in enumerate(doc['units']):
        index = cache.read_index(ctx.library, u['key'])
        counts = _counts(ctx, u['key'], report) or []
        for s in index['subsets']:
            sl = slice(s['start'], s['start'] + s['count'])
            ch, tk = index['chars'][sl], counts[sl]
            groups.append(_group(f"{u['label']} / {s['name']}", ch, tk, context, budget, unit=u['key'], ref=u['ref'],
                                 subset=s['name']))
            if (not unit or unit == u['key']) and (not subset or subset == s['name']):
                hist_values.extend(tk)
        longest = heapq.nlargest(LONGEST, longest + [(n, -n_unit, -i, index['chars'][i]) for i, n in enumerate(counts)])
        all_chars.extend(index['chars'])
        all_tokens.extend(counts)
    top = []
    for tokens, neg_unit, neg_line, chars in longest:
        u = doc['units'][-neg_unit]
        index = cache.read_index(ctx.library, u['key'])
        line = -neg_line
        name = cache.subset_of(index, line)
        start = next(s['start'] for s in index['subsets'] if s['name'] == name)
        top.append({'unit': u['key'], 'ref': u['ref'], 'subset': name, 'index': line - start, 'tokens': tokens,
                    'chars': chars})
    tokenizer = {k: resolved[k] for k in ('source', 'name', 'exact', 'detail', 'estimated_samples', 'attempts')}
    return {**base, 'state': 'ready', 'tokenizer': tokenizer,
            'overall': _group('all', all_chars, all_tokens, context, budget),
            'groups': groups, 'histogram': {'metric': 'tokens', **stats.histogram(hist_values, bins, context)},
            'longest': top}


def cancel_job(ctx, job_id: str) -> Dict[str, Any]:
    job = state_of(ctx).jobs.cancel(job_id)
    if job is None:
        raise errors.not_found('preview_job', job_id)
    return job.view()


def get_job(ctx, job_id: str) -> Dict[str, Any]:
    job = state_of(ctx).jobs.get(job_id)
    if job is None:
        raise errors.not_found('preview_job', job_id)
    return job.view()
