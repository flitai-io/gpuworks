"""Route inventory for the routes this package mounts (api.md §12 subset) and the shared error shapes."""

from conftest import make_app
from test_benchmarks_api import error_of

INVENTORY = {
    ('GET', '/catalog/metrics'), ('GET', '/catalog/filters'),
    ('POST', '/benchmarks/uploads'), ('POST', '/benchmarks/preview'), ('GET', '/benchmarks/uploads/<upload_id>'),
    ('GET', '/benchmarks'), ('POST', '/benchmarks'),
    ('GET', '/benchmarks/<name>'), ('PUT', '/benchmarks/<name>'), ('DELETE', '/benchmarks/<name>'),
    ('GET', '/benchmarks/<name>/rows'), ('GET', '/benchmarks/<name>/files/<path:file_name>'),
    ('GET', '/benchmarks/<name>/export'),
    ('GET', '/extractors'), ('POST', '/extractors'), ('POST', '/extractors/test'),
    ('GET', '/extractors/<ident>'), ('PUT', '/extractors/<ident>'), ('DELETE', '/extractors/<ident>'),
    ('GET', '/judges'), ('POST', '/judges'), ('POST', '/judges/render'), ('POST', '/judges/test'),
    ('GET', '/judges/<ident>'), ('PUT', '/judges/<ident>'), ('DELETE', '/judges/<ident>'),
    ('GET', '/scorers'), ('POST', '/scorers'), ('POST', '/scorers/test'),
    ('GET', '/catalog/structured-scorers'), ('POST', '/structured/test'), ('POST', '/structured/probe'),
    ('GET', '/tasks/<task_id>/structured'),
    ('GET', '/scorers/<name>'), ('PUT', '/scorers/<name>'), ('DELETE', '/scorers/<name>'),
    ('GET', '/tasks/<task_id>/results'), ('GET', '/tasks/<task_id>/samples'),
    ('GET', '/tasks/<task_id>/samples/<benchmark_ref>/<subset>/<int:index>'), ('GET', '/tasks/<task_id>/export.csv'),
    ('GET', '/compare'), ('GET', '/compare/samples'), ('GET', '/compare/export.csv'),
}


def test_inventory_is_complete_and_exact(dirs):
    app = make_app()
    found = set()
    for rule in app.url_map.iter_rules():
        if rule.rule.startswith('/api/v1/studio'):
            for method in rule.methods - {'HEAD', 'OPTIONS'}:
                found.add((method, rule.rule[len('/api/v1/studio'):]))
    assert found == INVENTORY


def test_method_not_allowed_and_unknown_route(api):
    resp = api.client.patch('/api/v1/studio/judges', headers={'X-Studio-Client': '1'})
    assert resp.status_code == 405
    assert error_of(resp)['code'] == 'studio.method_not_allowed' and error_of(resp)['params'] == {
        'allowed': ['GET', 'HEAD', 'OPTIONS', 'POST']}
    resp = api.get('/scorers/x/y/z')
    assert resp.status_code == 404 and error_of(resp)['code'] == 'studio.route_not_found'


def test_write_routes_require_client_header(api):
    for method, path in [('post', '/extractors'), ('post', '/judges/render'), ('post', '/scorers/test'),
                         ('put', '/judges/jt_aaaaaaaaaa'), ('delete', '/scorers/x')]:
        resp = getattr(api.client, method)('/api/v1/studio' + path, json={})
        assert resp.status_code == 403 and error_of(resp)['code'] == 'studio.client_header_required', path


def test_bodies_must_be_objects_and_unknown_keys_rejected(api):
    assert error_of(api.post('/extractors', ['x']))['message'] == 'Request body must be a JSON object'
    resp = api.post('/judges', {'name': 'x', 'prompt_template': '{pred}', 'labels': [], 'score_type': 'numeric',
                                'colour': 'red'})
    assert error_of(resp)['details'] == [{'path': 'colour', 'message': 'Extra inputs are not permitted',
                                          'file': None, 'line': None}]


def test_lookup_ids_never_escape_the_library(api, dirs):
    for path in ('/scorers/..', '/scorers/.hidden', '/judges/jt_..', '/extractors/ex_%2e%2e',
                 '/benchmarks/%2e%2e', '/benchmarks/a%2Fb'):
        assert api.get(path).status_code == 404, path


def test_per_run_endpoint_key_is_required_for_judge_test(api, dirs):
    import json
    import os
    os.makedirs(os.path.join(dirs['lib'], 'endpoints'))
    json.dump({'id': 'ep_bbbbbbbbbb', 'base_url': 'http://127.0.0.1:9/v1', 'key_mode': 'per_run'},
              open(os.path.join(dirs['lib'], 'endpoints', 'ep_bbbbbbbbbb.json'), 'w'))
    template = api.get('/judges/builtin:strict-correctness').get_json()
    resp = api.post('/judges/test', {'template': template, 'rows': [{'question': 'q', 'pred': 'p', 'gold': 'g'}],
                                     'judge_model': {'source': 'endpoint', 'endpoint_id': 'ep_bbbbbbbbbb',
                                                     'model': 'm'}})
    assert resp.status_code == 400 and error_of(resp)['params'] == {'endpoint_ids': ['ep_bbbbbbbbbb']}
