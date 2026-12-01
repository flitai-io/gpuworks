"""Contract plumbing: route inventory (api.md §12, task-core part) and the JSON Schema export."""

import json

# api.md §12 rows implemented by the task core; the library side (benchmarks, extractors, judges, scorers,
# catalog metrics/filters, results/compare/CSV) has its own inventory test (tests/studio_b/test_routes.py).
CORE_ROUTES = {
    ('GET', '/info'),
    ('GET', '/endpoints'), ('POST', '/endpoints'),
    ('GET', '/endpoints/<endpoint_id>'), ('PUT', '/endpoints/<endpoint_id>'), ('DELETE', '/endpoints/<endpoint_id>'),
    ('POST', '/endpoints/<endpoint_id>/test'), ('POST', '/endpoints/test'),
    ('GET', '/models'),
    ('GET', '/catalog/benchmarks'), ('GET', '/catalog/benchmarks/<ref>'),
    ('POST', '/compile'), ('POST', '/validate-yaml'),
    ('GET', '/suites'), ('POST', '/suites'),
    ('GET', '/suites/<suite_id>'), ('PUT', '/suites/<suite_id>'), ('DELETE', '/suites/<suite_id>'),
    ('GET', '/templates'), ('POST', '/templates'),
    ('GET', '/templates/<template_id>'), ('PUT', '/templates/<template_id>'), ('DELETE', '/templates/<template_id>'),
    ('POST', '/templates/<template_id>/duplicate'),
    ('GET', '/tasks'), ('POST', '/tasks'), ('POST', '/tasks/actions'),
    ('GET', '/tasks/<task_id>'), ('DELETE', '/tasks/<task_id>'),
    ('GET', '/tasks/<task_id>/progress'), ('GET', '/tasks/<task_id>/log'),
    ('POST', '/tasks/<task_id>/stop'), ('POST', '/tasks/<task_id>/resume'), ('POST', '/tasks/<task_id>/rerun'),
    ('POST', '/tasks/<task_id>/clone'),
}


def test_core_route_inventory(studio):
    client, _ = studio
    app = client.application
    found = set()
    for rule in app.url_map.iter_rules():
        if rule.endpoint.startswith('studio_api.') and rule.endpoint != 'studio_api._unrouted':
            for method in rule.methods - {'HEAD', 'OPTIONS'}:
                found.add((method, rule.rule[len('/api/v1/studio'):]))
    missing = CORE_ROUTES - found
    assert not missing, sorted(missing)


def test_export_is_one_valid_schema_document_with_the_contract_types(capsys):
    from evalscope_studio.schemas import export

    assert export.main([]) == 0
    doc = json.loads(capsys.readouterr().out)
    defs = doc['$defs']
    for name in ('ApiError', 'Endpoint', 'ModelsResponse', 'StudioTaskSpec', 'CompileResponse', 'Suite', 'Template',
                 'TaskSummary', 'TaskDetail', 'TaskList', 'Info', 'PlatformModelRef', 'EndpointModelRef'):
        assert name in defs, name
    assert defs['TaskSummary']['properties']['status']['enum'] == [
        'queued', 'starting', 'running', 'stopping', 'completed', 'failed', 'stopped', 'interrupted']
    assert defs['StudioTaskSpec']['additionalProperties'] is False
    refs = json.dumps(doc)
    assert '#/$defs/' in refs  # nested models are referenced, not inlined


def test_export_check_detects_drift(tmp_path):
    from evalscope_studio.schemas import export

    path = tmp_path / 'contracts.schema.json'
    path.write_text(export.render())
    assert export.main(['--check', str(path)]) == 0
    path.write_text('{}\n')
    assert export.main(['--check', str(path)]) == 1


def test_committed_schema_is_current():
    """build/apps/evalscope/studio/src/api/generated/contracts.schema.json must match the models."""
    import os

    from evalscope_studio.schemas import export

    here = os.path.dirname(os.path.abspath(__file__))
    committed = os.path.join(here, '..', '..', 'studio', 'src', 'api', 'generated', 'contracts.schema.json')
    if not os.path.exists(committed):
        import pytest

        pytest.skip('front-end tree not mounted next to studio_service')
    assert export.main(['--check', committed]) == 0
