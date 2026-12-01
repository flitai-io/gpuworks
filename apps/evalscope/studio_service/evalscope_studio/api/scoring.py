"""Routes: metric/filter catalogs, extractors, judge templates, Python scorers (api.md §4, §10)."""

from flask import Blueprint, Response, request

from .. import _compat as core
from ..scoring import catalog, extractors, judge_trial, judges, scorers


def _json():
    return request.get_json(silent=True)


def register_routes(bp: Blueprint) -> None:

    @bp.get('/catalog/metrics')
    def catalog_metrics():
        return catalog.metric_catalog()

    @bp.get('/catalog/filters')
    def catalog_filters():
        return catalog.filter_catalog()

    # ------------------------------------------------------------------ extractors
    @bp.get('/extractors')
    def extractor_list():
        return {'items': extractors.list_extractors()}

    @bp.post('/extractors')
    def extractor_create():
        return extractors.create(core.parse_body(extractors.ExtractorBody, _json())), 201

    @bp.post('/extractors/test')
    def extractor_test():
        return extractors.test_extractor(core.parse_body(extractors.ExtractorTest, _json()))

    @bp.get('/extractors/<ident>')
    def extractor_get(ident):
        return extractors.get(ident)

    @bp.put('/extractors/<ident>')
    def extractor_update(ident):
        extractors.get(ident)
        return extractors.update(ident, core.parse_body(extractors.ExtractorUpdate, _json()))

    @bp.delete('/extractors/<ident>')
    def extractor_delete(ident):
        extractors.delete(ident)
        return Response(status=204)

    # ------------------------------------------------------------------ judge templates
    @bp.get('/judges')
    def judge_list():
        return {'items': judges.list_judges()}

    @bp.post('/judges')
    def judge_create():
        return judges.create(core.parse_body(judges.JudgeBody, _json())), 201

    @bp.post('/judges/render')
    def judge_render():
        body = core.parse_body(judges.RenderRequest, _json())
        judges.check_template(body.template)
        return judges.render(body.template.model_dump(), body.sample)

    @bp.post('/judges/test')
    def judge_test():
        return judge_trial.run_trial(core.parse_body(judges.TestRequest, _json()))

    @bp.get('/judges/<ident>')
    def judge_get(ident):
        return judges.get(ident)

    @bp.put('/judges/<ident>')
    def judge_update(ident):
        judges.get(ident)
        return judges.update(ident, core.parse_body(judges.JudgeUpdate, _json()))

    @bp.delete('/judges/<ident>')
    def judge_delete(ident):
        judges.delete(ident)
        return Response(status=204)

    # ------------------------------------------------------------------ python scorers
    @bp.get('/scorers')
    def scorer_list():
        return {'items': scorers.list_scorers()}

    @bp.post('/scorers')
    def scorer_create():
        return scorers.create(core.parse_body(scorers.ScorerBody, _json())), 201

    @bp.post('/scorers/test')
    def scorer_test():
        return scorers.run_test(core.parse_body(scorers.ScorerTest, _json()))

    @bp.get('/scorers/<name>')
    def scorer_get(name):
        return scorers.get(name)

    @bp.put('/scorers/<name>')
    def scorer_update(name):
        scorers.read(name)
        return scorers.update(name, core.parse_body(scorers.ScorerUpdate, _json()))

    @bp.delete('/scorers/<name>')
    def scorer_delete(name):
        scorers.delete(name)
        return Response(status=204)
