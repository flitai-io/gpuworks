"""Routes: task results, samples, comparison and CSV exports (api.md §11)."""

import itertools

from flask import Blueprint, Response, request

from .. import _compat as core
from ..results import compare, export, reports, samples


def _csv(rows, filename: str) -> Response:
    rows = iter(rows)
    header = next(rows)  # computing the first row surfaces 4xx errors before streaming starts
    return Response(export.csv_lines(itertools.chain([header], rows)), mimetype='text/csv',
                    headers={'Content-Disposition': f'attachment; filename="{filename}"'})


def _sample_filters(args) -> dict:
    return {'subset': args.get('subset') or None,
            'only_wrong': core.parse_bool(args.get('only_wrong'), 'only_wrong'),
            'status': args.get('status') or None, 'q': args.get('q') or None, 'sort': args.get('sort') or 'index',
            'error_category': args.get('error_category') or None}


def register_routes(bp: Blueprint) -> None:

    @bp.get('/tasks/<task_id>/results')
    def task_results(task_id):
        return reports.task_results(task_id)

    @bp.get('/tasks/<task_id>/samples')
    def task_samples(task_id):
        page, size = core.parse_page(request.args, max_size=100)
        return samples.list_samples(task_id, request.args.get('benchmark'), page, size, **_sample_filters(request.args))

    @bp.get('/tasks/<task_id>/samples/<benchmark_ref>/<subset>/<int:index>')
    def task_sample(task_id, benchmark_ref, subset, index):
        return samples.get_sample(task_id, benchmark_ref, subset, index)

    @bp.get('/tasks/<task_id>/export.csv')
    def task_export(task_id):
        what = request.args.get('what') or 'summary'
        if what == 'summary':
            return _csv(export.summary_rows(task_id), f'{task_id}-summary.csv')
        if what == 'samples':
            rows = export.sample_rows(task_id, request.args.get('benchmark'), request.args.get('subset') or None,
                                      core.parse_bool(request.args.get('only_wrong'), 'only_wrong'))
            return _csv(rows, f'{task_id}-samples.csv')
        raise core.invalid_request('what must be summary or samples', [core.detail('what', 'invalid')])

    @bp.get('/compare')
    def compare_tasks():
        return compare.compare(compare.parse_tasks(request.args.get('tasks'), 2, 8))

    @bp.get('/compare/samples')
    def compare_samples():
        page, size = core.parse_page(request.args, max_size=100)
        return compare.compare_samples(compare.parse_tasks(request.args.get('tasks'), 2, 4),
                                       request.args.get('benchmark'), request.args.get('subset') or None,
                                       request.args.get('diff') or 'all', page, size)

    @bp.get('/compare/export.csv')
    def compare_export():
        task_ids = compare.parse_tasks(request.args.get('tasks'), 2, 8)
        return _csv(export.compare_rows(task_ids), 'compare.csv')
