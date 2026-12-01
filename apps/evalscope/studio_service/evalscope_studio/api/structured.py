"""Routes: structured output and tool calls (api.md §13) — scorer catalog, try-out, engine probe, summary."""

from flask import Blueprint, request

from .. import _compat as core
from ..results import structured_summary
from ..scoring import structured_trial


def register_routes(bp: Blueprint) -> None:

    @bp.get('/catalog/structured-scorers')
    def structured_scorer_catalog():
        return structured_trial.scorer_catalog()

    @bp.post('/structured/test')
    def structured_test():
        return structured_trial.run_test(core.parse_body(structured_trial.StructuredTestRequest,
                                                         request.get_json(silent=True)))

    @bp.post('/structured/probe')
    def structured_probe():
        return structured_trial.run_probe(core.parse_body(structured_trial.ProbeRequest,
                                                          request.get_json(silent=True)))

    @bp.get('/tasks/<task_id>/structured')
    def task_structured(task_id):
        benchmark = request.args.get('benchmark')
        if not benchmark:
            raise core.StudioError(400, 'result.benchmark_required', 'Choose a benchmark (?benchmark=custom:faq)')
        return structured_summary.summary(task_id, benchmark)
