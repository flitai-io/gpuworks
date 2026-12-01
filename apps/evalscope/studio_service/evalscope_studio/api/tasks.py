"""Tasks (api.md §8): create (single/batch), list, detail, progress, log, stop, resume, rerun, clone, delete."""

from typing import Any, Dict, List, Optional

from flask import request

from .. import errors
from ..context import current_ctx
from ..errors import StudioError, detail
from ..ids import now_iso, parse_time
from ..runner import views
from ..runner.creation import check_keys, create_tasks
from ..runner.taskstore import RESUMABLE_STATUSES, STATUSES, close_open_attempt
from ..schemas.tasks import (ResumeRequest, RerunRequest, TaskActionsRequest, TaskActionsResponse, TaskCreated,
                             TaskCreateRequest, TaskDetail, TaskList, TaskLog, TaskProgressResponse, TaskSummary)
from ..schemas.templates import DraftCreated
from ._bp import bp
from ._common import body, no_content, page_params, paginate, query_int, query_list, respond
from .templates import create_draft

COPY_SUFFIX = ' (副本)'
SORTS = {'created_at': ('created_at', True), '-created_at': ('created_at', True), '+created_at': ('created_at', False),
         'primary_score': ('primary_score', False), '-primary_score': ('primary_score', True),
         'duration_s': ('duration_s', False), '-duration_s': ('duration_s', True)}


def _summaries(ctx, records: List[dict]) -> List[dict]:
    positions = views.queue_positions(ctx, records)
    return [views.summary(ctx, r, positions) for r in records]


# ---------------------------------------------------------------------------
# create / list
# ---------------------------------------------------------------------------


@bp.route('/tasks', methods=['POST'])
def create():
    req = body(TaskCreateRequest)
    ctx = current_ctx()
    spec = req.spec.model_dump(mode='json')
    batch = req.batch.model_dump(mode='json') if req.batch else None
    if not req.start:
        name = spec.get('name') or (spec.get('model') or {}).get('model') or 'draft'
        draft = create_draft(ctx, name, spec, batch)
        return respond({'draft_id': draft['id']}, 201, model=DraftCreated)
    batch_id, records = create_tasks(ctx, spec, batch, req.api_keys)
    return respond({'batch_id': batch_id, 'tasks': _summaries(ctx, records)}, 201, model=TaskCreated)


def _time_arg(name: str, end_of_day: bool):
    raw = request.args.get(name)
    if not raw:
        return None
    try:
        value = parse_time(raw)
    except ValueError:
        raise errors.invalid_request(f'{name} must be an ISO date or date-time', [detail(name, 'invalid date')])
    if end_of_day and len(raw) == 10:
        value = value.replace(hour=23, minute=59, second=59, microsecond=999999)
    return value


def _matches(item: dict, record: dict, args: Dict[str, Any]) -> bool:
    model = item.get('model') or {}
    if args['model'] and model.get('model') != args['model']:
        return False
    if args['endpoint_id'] and model.get('endpoint_id') != args['endpoint_id']:
        return False
    if args['benchmark'] and args['benchmark'] not in item['benchmark_refs']:
        return False
    if args['batch_id'] and item['batch_id'] != args['batch_id']:
        return False
    if args['suite_id'] and item.get('suite_id') != args['suite_id']:
        return False
    if args['q']:
        haystack = ' '.join([item['name'], item['model_label']] + item['benchmark_refs']).lower()
        if args['q'] not in haystack:
            return False
    created = parse_time(item['created_at']) if item.get('created_at') else None
    if args['from'] and (created is None or created < args['from']):
        return False
    if args['to'] and (created is None or created > args['to']):
        return False
    return True


@bp.route('/tasks', methods=['GET'])
def list_tasks():
    ctx = current_ctx()
    statuses = query_list('status')
    unknown = [s for s in statuses if s not in STATUSES]
    if unknown:
        raise errors.invalid_request(f'Unknown status {unknown[0]}', [detail('status', f'expected one of {list(STATUSES)}')])
    sort = request.args.get('sort') or 'created_at'
    if sort not in SORTS:
        raise errors.invalid_request(f'Unknown sort {sort}', [detail('sort', f'expected one of {sorted(SORTS)}')])
    page, size = page_params()
    args = {'model': request.args.get('model'), 'endpoint_id': request.args.get('endpoint_id'),
            'benchmark': request.args.get('benchmark'), 'batch_id': request.args.get('batch_id'),
            'suite_id': request.args.get('suite_id'), 'q': (request.args.get('q') or '').strip().lower(),
            'from': _time_arg('created_from', False), 'to': _time_arg('created_to', True)}
    records = ctx.tasks.records()
    order = {r['task_id']: (r.get('created_at') or '', r.get('created_ns') or 0, r['task_id']) for r in records}
    items = [s for s, r in zip(_summaries(ctx, records), records) if _matches(s, r, args)]
    counts: Dict[str, int] = {}
    for item in items:
        counts[item['status']] = counts.get(item['status'], 0) + 1
    if statuses:
        items = [i for i in items if i['status'] in statuses]
    key, reverse = SORTS[sort]
    if key == 'created_at':
        items.sort(key=lambda i: order[i['task_id']], reverse=reverse)
    else:
        def sort_key(i):
            value = (i['primary_score'] or {}).get('value') if key == 'primary_score' else i.get(key)
            return value
        present = [i for i in items if sort_key(i) is not None]
        missing = [i for i in items if sort_key(i) is None]
        present.sort(key=sort_key, reverse=reverse)
        items = present + missing  # unknown values last in both directions
    return respond({**paginate(items, page, size), 'counts': counts}, model=TaskList)


# ---------------------------------------------------------------------------
# one task: reads
# ---------------------------------------------------------------------------


@bp.route('/tasks/<task_id>', methods=['GET'])
def get_task(task_id):
    ctx = current_ctx()
    return respond(views.detail(ctx, ctx.tasks.require(task_id)), model=TaskDetail)


@bp.route('/tasks/<task_id>/progress', methods=['GET'])
def get_progress(task_id):
    ctx = current_ctx()
    return respond(views.progress_response(ctx, ctx.tasks.require(task_id)), model=TaskProgressResponse)


@bp.route('/tasks/<task_id>/log', methods=['GET'])
def get_log(task_id):
    from evalscope.service.utils.log import get_log_content

    ctx = current_ctx()
    ctx.tasks.require(task_id)
    start_line = query_int('start_line', None, minimum=0)
    page = query_int('page', 500, minimum=1, maximum=10000)
    content = get_log_content(task_id, 'logs/eval_log.log', start_line=start_line, page=page)
    return respond({'task_id': task_id, **content}, model=TaskLog)


# ---------------------------------------------------------------------------
# one task: actions (also used by POST /tasks/actions)
# ---------------------------------------------------------------------------


def stop_task(ctx, task_id: str) -> dict:
    with ctx.scheduler.hold():
        record = ctx.tasks.require(task_id)
        status = views.status_of(ctx, record)
        if status == 'queued' or (status == 'interrupted' and record.get('state') == 'queued'):
            record = ctx.tasks.set_state(task_id, 'stopped')
        elif status in ('starting', 'running'):
            record = ctx.tasks.set_state(task_id, 'stopping')
            ctx.scheduler.request_stop(task_id)
        elif status == 'stopping':
            ctx.scheduler.request_stop(task_id)
        else:
            raise StudioError(409, 'task.not_running', f'Task {task_id} is {status}', {'status': status})
    return views.summary(ctx, record)


def resume_task(ctx, task_id: str, api_keys: Dict[str, str], rerun_review: bool) -> dict:
    with ctx.scheduler.hold():
        record = ctx.tasks.require(task_id)
        status = views.status_of(ctx, record)
        if status not in RESUMABLE_STATUSES:
            raise StudioError(409, 'task.not_resumable', f'Task {task_id} is {status}', {'status': status})
        refs = [r for r in ((record.get('spec') or {}).get('model'), record.get('judge_model')) if r]
        from ..endpoint_service import per_run_endpoints

        keys = check_keys(list(per_run_endpoints(ctx.library, refs)), api_keys)

        def mutate(r):
            close_open_attempt(r, 'interrupted')
            r['state'] = 'queued'
            r['state_changed_at'] = now_iso()
            r['rerun_review'] = bool(rerun_review)
            r['error'] = None

        record = ctx.tasks.update(task_id, mutate)
        ctx.scheduler.put_keys(task_id, keys)
    ctx.scheduler.notify()
    return views.summary(ctx, record, views.queue_positions(ctx, ctx.tasks.records()))


def delete_task(ctx, task_id: str) -> None:
    with ctx.scheduler.hold():
        record = ctx.tasks.require(task_id)
        status = views.status_of(ctx, record)
        if status in ('queued', 'starting', 'running', 'stopping'):
            raise StudioError(409, 'task.running', f'Task {task_id} is {status}; stop it first', {'status': status})
        ctx.tasks.delete(task_id)
        ctx.scheduler.keys.pop(task_id, None)


@bp.route('/tasks/<task_id>/stop', methods=['POST'])
def stop(task_id):
    return respond(stop_task(current_ctx(), task_id), model=TaskSummary)


@bp.route('/tasks/<task_id>/resume', methods=['POST'])
def resume(task_id):
    req = body(ResumeRequest, optional=True)
    return respond(resume_task(current_ctx(), task_id, req.api_keys, req.rerun_review), model=TaskSummary)


@bp.route('/tasks/<task_id>/rerun', methods=['POST'])
def rerun(task_id):
    req = body(RerunRequest, optional=True)
    ctx = current_ctx()
    record = ctx.tasks.require(task_id)
    spec = dict(record['spec'])
    spec['name'] = spec.get('name') or record.get('name') or ''
    batch_id, records = create_tasks(ctx, spec, None, req.api_keys)
    return respond({'batch_id': batch_id, 'tasks': _summaries(ctx, records)}, 201, model=TaskCreated)


@bp.route('/tasks/<task_id>/clone', methods=['POST'])
def clone(task_id):
    ctx = current_ctx()
    record = ctx.tasks.require(task_id)
    name = (record.get('name') or record['spec'].get('name') or task_id) + COPY_SUFFIX
    draft = create_draft(ctx, name, {**record['spec'], 'name': name})
    return respond({'draft_id': draft['id']}, 201, model=DraftCreated)


@bp.route('/tasks/<task_id>', methods=['DELETE'])
def delete(task_id):
    delete_task(current_ctx(), task_id)
    return no_content()


@bp.route('/tasks/actions', methods=['POST'])
def actions():
    req = body(TaskActionsRequest)
    ctx = current_ctx()
    results = []
    for task_id in req.task_ids:
        error: Optional[dict] = None
        try:
            if req.action == 'stop':
                stop_task(ctx, task_id)
            elif req.action == 'resume':
                resume_task(ctx, task_id, req.api_keys, req.rerun_review)
            else:
                delete_task(ctx, task_id)
        except StudioError as exc:
            error = exc.short()
        results.append({'task_id': task_id, 'ok': error is None, 'error': error})
    return respond({'results': results}, model=TaskActionsResponse)
