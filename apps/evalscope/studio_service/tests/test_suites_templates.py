"""Suites (api.md §6) and templates/drafts (§7)."""

import pytest

from helpers import delete, error_of, post, put

QWEN = {'source': 'platform', 'model': 'Qwen/Qwen3-0.6B-3a8f'}
SUITE_KEYS = {'id', 'builtin', 'name', 'description', 'benchmarks', 'params', 'requires', 'estimate', 'available',
              'unavailable_reason', 'revision'}


def test_builtin_suites_listed_first_with_derived_fields(lstudio, fake_lib):
    client, _ = lstudio
    items = client.get('/api/v1/studio/suites').get_json()['items']
    ids = [s['id'] for s in items]
    assert ids == ['builtin:quick-checkup', 'builtin:chinese', 'builtin:math', 'builtin:knowledge',
                   'builtin:instruction', 'builtin:code', 'builtin:tool-calling', 'builtin:my-datasets']
    quick = items[0]
    assert set(quick) == SUITE_KEYS
    assert quick == {
        'id': 'builtin:quick-checkup', 'builtin': True,
        'name': {'zh': '快速体检', 'en': 'Quick check-up'},
        'description': quick['description'],
        'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main']}},
                       {'ref': 'builtin:arc', 'args': {'subset_list': ['ARC-Challenge']}},
                       {'ref': 'builtin:ifeval', 'args': {}}],
        'params': {'limit': 50}, 'requires': [], 'estimate': {'samples': 150}, 'available': True,
        'unavailable_reason': None, 'revision': 1}
    by_id = {s['id']: s for s in items}
    assert by_id['builtin:code']['requires'] == ['sandbox']
    assert by_id['builtin:code']['available'] is False and by_id['builtin:code']['unavailable_reason'] == 'sandbox_unavailable'
    assert by_id['builtin:code']['estimate'] == {'samples': 164}
    assert by_id['builtin:my-datasets']['unavailable_reason'] == 'no_custom_benchmarks'
    assert by_id['builtin:math']['estimate'] == {'samples': 100 + 433 + 30}
    fake_lib.add_benchmark('faq', {'default': 3})
    assert client.get('/api/v1/studio/suites/builtin:my-datasets').get_json()['available'] is True


def test_every_builtin_suite_references_existing_benchmarks_and_subsets():
    from evalscope_studio import suites
    from evalscope_studio.runner import builtin

    for suite in suites.builtin_suites():
        for item in suite['benchmarks']:
            name = item['ref'].split(':', 1)[1]
            assert builtin.exists(name), item
            known = set(builtin.subset_counts(name))
            assert set(item['args'].get('subset_list') or []) <= known, (suite['id'], name)


def test_offline_suite_is_unavailable(lstudio, monkeypatch, tmp_path):
    client, _ = lstudio
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    monkeypatch.setenv('MODELSCOPE_CACHE', str(tmp_path / 'empty'))
    body = client.get('/api/v1/studio/suites/builtin:quick-checkup').get_json()
    assert body['available'] is False and body['unavailable_reason'] == 'dataset_offline'


def test_user_suite_crud(lstudio):
    client, _ = lstudio
    r = post(client, '/api/v1/studio/suites', {'name': '周回归', 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}],
                                              'params': {'limit': 10}})
    assert r.status_code == 201
    suite = r.get_json()
    assert suite['id'].startswith('su_') and suite['builtin'] is False
    assert suite['name'] == {'zh': '周回归', 'en': '周回归'} and suite['description'] == {'zh': '', 'en': ''}
    assert suite['estimate'] == {'samples': 10} and suite['revision'] == 1
    r = put(client, f"/api/v1/studio/suites/{suite['id']}", {'name': {'en': 'Weekly'}, 'description': 'd',
                                                             'benchmarks': [{'ref': 'builtin:arc', 'args': {}}],
                                                             'params': {'limit': 5}, 'revision': 1})
    assert r.status_code == 200
    assert r.get_json()['name'] == {'zh': 'Weekly', 'en': 'Weekly'} and r.get_json()['estimate'] == {'samples': 10}
    r = put(client, f"/api/v1/studio/suites/{suite['id']}", {'name': 'x', 'benchmarks': [{'ref': 'builtin:arc'}],
                                                             'revision': 1})
    assert r.status_code == 409 and error_of(r)['code'] == 'studio.revision_conflict'
    ids = [s['id'] for s in client.get('/api/v1/studio/suites').get_json()['items']]
    assert ids[-1] == suite['id']
    assert delete(client, f"/api/v1/studio/suites/{suite['id']}").status_code == 204
    assert client.get(f"/api/v1/studio/suites/{suite['id']}").status_code == 404


@pytest.mark.parametrize('method', ['put', 'delete'])
def test_builtin_suite_is_read_only(lstudio, method):
    client, _ = lstudio
    url = '/api/v1/studio/suites/builtin:quick-checkup'
    r = put(client, url, {'name': 'x', 'benchmarks': [{'ref': 'builtin:arc'}], 'revision': 1}) if method == 'put' \
        else delete(client, url)
    assert r.status_code == 409 and error_of(r)['code'] == 'studio.builtin_readonly'
    r = delete(client, '/api/v1/studio/suites/builtin:nope')
    assert r.status_code == 404


@pytest.mark.parametrize('bad', [
    {'name': 'x', 'benchmarks': []},
    {'name': 'x', 'benchmarks': [{'ref': 'builtin:gsm8k'}], 'params': {'limit': -1}},
    {'name': 'x', 'benchmarks': [{'ref': 'builtin:gsm8k'}], 'params': {'bogus': 1}},
])
def test_suite_validation(lstudio, bad):
    client, _ = lstudio
    r = post(client, '/api/v1/studio/suites', bad)
    assert r.status_code == 400 and error_of(r)['code'] == 'studio.invalid_request'


def test_suite_in_use_by_template(lstudio):
    client, _ = lstudio
    suite = post(client, '/api/v1/studio/suites', {'name': 's', 'benchmarks': [{'ref': 'builtin:gsm8k'}]}).get_json()
    tp = post(client, '/api/v1/studio/templates', {'kind': 'template', 'name': 't', 'spec': {},
                                                  'batch': {'models': [QWEN], 'suite_ids': [suite['id']]}}).get_json()
    r = delete(client, f"/api/v1/studio/suites/{suite['id']}")
    assert r.status_code == 409 and error_of(r)['params']['used_by'] == [tp['id']]


# ---------------------------------------------------------------------------
# templates
# ---------------------------------------------------------------------------


def _spec(**over):
    spec = {'name': 'Qwen 回归', 'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main']}}],
            'params': {'limit': 5}}
    spec.update(over)
    return spec


def test_template_create_get_and_compile_errors(lstudio):
    client, _ = lstudio
    r = post(client, '/api/v1/studio/templates', {'kind': 'template', 'name': '每周回归', 'description': '',
                                                 'spec': _spec()})
    assert r.status_code == 201
    tp = r.get_json()
    assert set(tp) == {'id', 'kind', 'name', 'description', 'spec', 'batch', 'created_at', 'updated_at', 'revision',
                       'compile_errors'}
    assert tp['id'].startswith('tp_') and tp['compile_errors'] == [] and tp['batch'] is None
    assert tp['spec']['params']['limit'] == 5 and tp['spec']['params']['repeats'] == 1  # normalised spec
    assert tp['spec']['benchmarks'] == [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main']}}]
    # an incomplete draft is saved, with its errors
    r = post(client, '/api/v1/studio/templates', {'kind': 'draft', 'name': '草稿', 'spec': {'name': 'x'}})
    assert r.status_code == 201
    codes = [e['code'] for e in r.get_json()['compile_errors']]
    assert codes == ['spec.task_config_invalid', 'spec.task_config_invalid']
    assert client.get(f"/api/v1/studio/templates/{tp['id']}").get_json()['name'] == '每周回归'


def test_template_list_filter_search_paging_and_summary(lstudio):
    client, _ = lstudio
    ids = []
    for i in range(5):
        kind = 'draft' if i % 2 else 'template'
        ids.append(post(client, '/api/v1/studio/templates', {'kind': kind, 'name': f'name {i}', 'spec': _spec()}).get_json()['id'])
    body = client.get('/api/v1/studio/templates?kind=template&page_size=2').get_json()
    assert body['total'] == 3 and body['page'] == 1 and body['page_size'] == 2 and len(body['items']) == 2
    item = body['items'][0]
    assert set(item) == {'id', 'kind', 'name', 'description', 'model_label', 'benchmark_refs', 'has_batch',
                         'created_at', 'updated_at', 'revision'}
    assert item['model_label'] == 'Qwen/Qwen3-0.6B-3a8f' and item['benchmark_refs'] == ['builtin:gsm8k']
    assert client.get('/api/v1/studio/templates?q=NAME 3').get_json()['total'] == 1
    assert client.get('/api/v1/studio/templates?kind=other').status_code == 400
    assert client.get('/api/v1/studio/templates?page_size=500').status_code == 400
    assert client.get('/api/v1/studio/templates?page=0').status_code == 400


def test_template_update_duplicate_delete(lstudio):
    client, _ = lstudio
    tp = post(client, '/api/v1/studio/templates', {'kind': 'template', 'name': 't', 'spec': _spec()}).get_json()
    url = f"/api/v1/studio/templates/{tp['id']}"
    r = put(client, url, {'kind': 'template', 'name': 't2', 'spec': _spec(), 'revision': 1,
                          'batch': {'models': [QWEN], 'suite_ids': ['builtin:quick-checkup'], 'benchmark_sets': []}})
    assert r.status_code == 200 and r.get_json()['revision'] == 2
    assert r.get_json()['batch'] == {'models': [QWEN], 'suite_ids': ['builtin:quick-checkup'], 'benchmark_sets': []}
    r = put(client, url, {'kind': 'template', 'name': 't3', 'spec': _spec(), 'revision': 1})
    assert r.status_code == 409
    r = post(client, f'{url}/duplicate')
    assert r.status_code == 201
    dup = r.get_json()
    assert dup['id'] != tp['id'] and dup['name'] == 't2 (副本)' and dup['revision'] == 1 and dup['batch'] is not None
    assert delete(client, url).status_code == 204
    assert client.get(url).status_code == 404
    assert post(client, f'{url}/duplicate').status_code == 404


@pytest.mark.parametrize('bad', [
    {'kind': 'other', 'name': 'x', 'spec': {}},
    {'kind': 'template', 'name': '', 'spec': {}},
    {'kind': 'template', 'name': 'x'},
    {'kind': 'template', 'name': 'x', 'spec': {'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'oops': 1}}]}},
])
def test_template_validation(lstudio, bad):
    client, _ = lstudio
    r = post(client, '/api/v1/studio/templates', bad)
    assert r.status_code == 400 and error_of(r)['code'] == 'studio.invalid_request'
