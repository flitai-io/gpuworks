"""GET /catalog/benchmarks (api.md §4): built-ins from the service catalogue plus the provider's custom entries."""

import json
import os

from helpers import error_of


def test_default_list_has_curated_builtins_and_custom(lstudio, fake_lib, monkeypatch, tmp_path):
    client, ctx = lstudio
    monkeypatch.setenv('MODELSCOPE_CACHE', str(tmp_path / 'empty-cache'))  # nothing cached
    fake_lib.add_benchmark('faq', {'geo': 2, 'math': 1})
    items = client.get('/api/v1/studio/catalog/benchmarks').get_json()['items']
    gsm8k = next(i for i in items if i['ref'] == 'builtin:gsm8k')
    assert {k: gsm8k[k] for k in gsm8k if k != 'description'} == {
        'ref': 'builtin:gsm8k', 'name': 'gsm8k', 'pretty_name': 'GSM8K', 'kind': 'builtin', 'category': 'llm',
        'tags': ['Math', 'Reasoning'], 'subsets': ['main'], 'total_samples': 1319, 'few_shot_num': 4,
        'metrics': ['accuracy'], 'dataset_id': 'AI-ModelScope/gsm8k', 'cached': False, 'requires': [],
        'judge_customizable': False}
    assert gsm8k['description']['en'].startswith('GSM8K (Grade School Math 8K)')
    assert gsm8k['description']['zh'] and '#' not in gsm8k['description']['zh'][:2]
    assert next(i for i in items if i['ref'] == 'custom:faq')['total_samples'] == 3
    assert not any(i['ref'] == 'builtin:humaneval' for i in items)  # not in the curated list
    cache = json.load(open(os.path.join(ctx.library.cache_dir, 'judge_customizable.json')))
    assert list(cache.values())[0]['gsm8k'] is False


def test_filters_and_include_all(lstudio):
    client, _ = lstudio
    q = lambda s: [i['ref'] for i in client.get('/api/v1/studio/catalog/benchmarks' + s).get_json()['items']]  # noqa
    assert q('?q=gsm') == ['builtin:gsm8k', 'builtin:mgsm']
    assert 'builtin:gsm8k' in q('?tag=math') and 'builtin:arc' not in q('?tag=math')
    assert all(r.startswith('builtin:') for r in q('?category=multimodal'))
    everything = client.get('/api/v1/studio/catalog/benchmarks?include_all=1').get_json()['items']
    humaneval = next(i for i in everything if i['ref'] == 'builtin:humaneval')
    assert humaneval['requires'] == ['sandbox']
    assert client.get('/api/v1/studio/catalog/benchmarks?include_all=yes').status_code == 400


def test_single_item_with_meta_and_full_description(lstudio, fake_lib):
    client, _ = lstudio
    body = client.get('/api/v1/studio/catalog/benchmarks/builtin:gsm8k').get_json()
    assert body['meta']['dataset_id'] == 'AI-ModelScope/gsm8k'
    assert body['description']['en'].lstrip().startswith('# ') or '## Overview' in body['description']['en']
    fake_lib.add_benchmark('faq', {'default': 3})
    body = client.get('/api/v1/studio/catalog/benchmarks/custom:faq').get_json()
    assert body['kind'] == 'custom' and body['meta']['name'] == 'faq'
    for ref in ('builtin:nope_x', 'custom:missing', 'gsm8k'):
        r = client.get(f'/api/v1/studio/catalog/benchmarks/{ref}')
        assert r.status_code == 404 and error_of(r)['code'] == 'studio.not_found'
