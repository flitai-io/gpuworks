"""Scoring routes: catalogs, extractors, judge templates (render + test), Python scorers (api.md §4, §10)."""

import json
import os

import pytest

from conftest import FAQ_JSONL, FAQ_MAPPING, SCORER_CODE, create_benchmark
from fake_openai import FakeOpenAI
from test_benchmarks_api import error_of


# ------------------------------------------------------------------ catalogs


def test_metric_catalog(api):
    body = api.get('/catalog/metrics').get_json()
    names = [m['name'] for m in body['items']]
    assert names == ['accuracy', 'exact_match', 'math_acc', 'anls', 'multi_choice_acc', 'BLEU', 'Rouge']
    assert body['items'][0] == {
        'name': 'accuracy', 'aliases': ['acc'], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
        'args': [{'name': 'allow_inclusion', 'type': 'bool', 'default': False},
                 {'name': 'numeric', 'type': 'bool', 'default': False}],
        'applies_to': ['qa', 'mcq'],
        'description': {'zh': '抽取结果与参考答案完全一致记 1', 'en': '1 when the extracted answer equals the reference'}}
    assert body['report_names'] == ['accuracy', 'normalized_score', 'judge_score', 'contains_any', 'contains_all',
                                    'precision', 'recall', 'f1']


def test_report_names_are_all_in_the_semantic_catalog():
    from evalscope.metrics.semantics.catalog import METRIC_DEFINITIONS
    from evalscope_studio.scoring.catalog import report_names
    assert all(n in METRIC_DEFINITIONS for n in report_names())


def test_filter_catalog_matches_registry(api):
    import evalscope.filters  # noqa: F401
    from evalscope.api.registry import FILTER_REGISTRY
    from evalscope_studio.plugins.filters import register_studio_filters
    register_studio_filters()
    items = api.get('/catalog/filters').get_json()['items']
    assert items[0] == {'name': 'regex', 'args': [{'name': 'regex_pattern', 'type': 'string', 'required': True},
                                                  {'name': 'group_select', 'type': 'int', 'default': 0},
                                                  {'name': 'fallback', 'type': 'string', 'default': '[invalid]'}],
                        'description': {'zh': '用正则抽取第 group_select 个匹配（负数从后往前）',
                                        'en': 'Regex match, pick one occurrence'}}
    assert all(item['name'] in FILTER_REGISTRY for item in items)


# ------------------------------------------------------------------ extractors

PRESET_CASES = [
    ('builtin:answer-letter', ['<think>A?</think>ANSWER: C', '答案：B。', 'I think\nD', 'none'], ['C', 'B', 'D', '']),
    ('builtin:last-number', ['Total is 1,234.', 'from 3 to -7.5', 'x = +12', 'no number'], ['1234', '-7.5', '12', '']),
    ('builtin:boxed', ['so \\boxed{\\frac{1}{2}} and \\boxed{42}', 'none'], ['42', '[invalid]']),
    ('builtin:answer-is', ['The answer is: Paris\nbye', '答案是：北京'], ['Paris', '北京']),
    ('builtin:last-line', ['line one\nfinal line  \n\n'], ['final line']),
    ('builtin:strip-thinking', ['<think>x</think>  hi'], ['  hi']),
]


@pytest.mark.parametrize('ident, outputs, expected', PRESET_CASES)
def test_builtin_presets_extract(api, ident, outputs, expected):
    preset = api.get('/extractors/' + ident).get_json()
    resp = api.post('/extractors/test', {'filters': preset['filters'], 'outputs': outputs})
    assert [r['output'] for r in resp.get_json()['results']] == expected


def test_extractor_test_literal_and_errors(api):
    regex = {'name': 'regex', 'args': {'regex_pattern': 'answer is:\\s*(.+)$', 'group_select': 0}}
    resp = api.post('/extractors/test', {'filters': [regex],
                                         'outputs': ['Let me think. The answer is: Paris', 'I do not know.']})
    assert resp.get_json() == {'results': [
        {'input': 'Let me think. The answer is: Paris', 'output': 'Paris', 'error': None},
        {'input': 'I do not know.', 'output': '[invalid]', 'error': None}]}
    bad = api.post('/extractors/test', {'filters': [{'name': 'regex', 'args': {'regex_pattern': '('}}],
                                        'outputs': ['a', 'b']}).get_json()['results']
    assert bad[0]['error'] == bad[1]['error'] and bad[0]['error'].startswith('error: missing )')
    resp = api.post('/extractors/test', {'filters': [{'name': 'magic'}], 'outputs': ['a']})
    assert resp.status_code == 400 and error_of(resp)['code'] == 'extractor.unknown_filter'
    resp = api.post('/extractors/test', {'filters': [{'name': 'regex', 'args': {}}], 'outputs': ['x'] * 51})
    assert resp.status_code == 400 and error_of(resp)['details'][0]['path'] == 'outputs'


def test_extractor_crud(api):
    items = api.get('/extractors').get_json()['items']
    assert [i['id'] for i in items] == ['builtin:answer-letter', 'builtin:last-number', 'builtin:boxed',
                                        'builtin:answer-is', 'builtin:last-line', 'builtin:strip-thinking']
    assert items[0]['builtin'] is True and items[0]['revision'] == 1
    body = {'name': '最后的 X', 'description': '', 'filters': [{'name': 'regex', 'args': {'regex_pattern': 'X(\\d)'}}]}
    created = api.post('/extractors', body)
    assert created.status_code == 201
    ex = created.get_json()
    assert ex['id'].startswith('ex_') and ex['name'] == {'zh': '最后的 X', 'en': '最后的 X'} and ex['builtin'] is False
    assert ex['revision'] == 1
    dup = api.post('/extractors', dict(body, filters=[{'name': 'regex'}, {'name': 'regex'}]))
    assert error_of(dup)['code'] == 'extractor.duplicate_filter'
    upd = api.put('/extractors/' + ex['id'], dict(body, revision=1, name={'zh': '甲', 'en': 'A'}))
    assert upd.status_code == 200 and upd.get_json()['revision'] == 2
    assert api.put('/extractors/' + ex['id'], dict(body, revision=1)).status_code == 409
    ro = api.put('/extractors/builtin:boxed', dict(body, revision=1))
    assert ro.status_code == 409 and error_of(ro)['code'] == 'studio.builtin_readonly'
    assert api.delete('/extractors/builtin:boxed').status_code == 409
    assert api.get('/extractors/builtin:nope').status_code == 404
    assert api.delete('/extractors/' + ex['id']).status_code == 204
    assert api.get('/extractors/' + ex['id']).status_code == 404


def test_extractor_in_use_by_benchmark(api):
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    ex = api.post('/extractors', {'name': 'x', 'filters': [{'name': 'remove_whitespace'}]}).get_json()
    spec = api.get('/benchmarks/faq').get_json()
    api.put('/benchmarks/faq', {'revision': spec['revision'], 'scoring': dict(spec['scoring'], extractor_id=ex['id'])})
    resp = api.delete('/extractors/' + ex['id'])
    assert resp.status_code == 409 and error_of(resp)['params']['used_by'] == ['custom:faq']


# ------------------------------------------------------------------ judge templates

TEMPLATE = {
    'name': '0–10 分质量评分', 'description': '', 'score_type': 'pattern', 'system_prompt': '你是严格的评审。',
    'prompt_template': '请根据参考答案为回答打分。\n[问题]\n{question}\n[参考答案]\n{gold}\n[回答]\n{pred}\n\n评分标准：\n{scale}',
    'labels': [{'label': '10', 'score': 1.0, 'description': '完全正确且完整'},
               {'label': '5', 'score': 0.5, 'description': '部分正确'},
               {'label': '0', 'score': 0.0, 'description': '错误或未作答'}],
    'requires_reference': True, 'default_judge_model': {'source': 'platform', 'model': 'Qwen/Qwen3-0.6B-3a8f'},
    'generation_config': {'temperature': 0, 'max_tokens': 1024}, 'repeats': 1, 'aggregation': 'mean'}


def test_judge_render_literal(api):
    resp = api.post('/judges/render', {'template': TEMPLATE, 'sample': {'question': 'What is 2 + 3?',
                                                                        'pred': 'The answer is 5', 'gold': '5'}})
    body = resp.get_json()
    assert body['system_prompt'] == '你是严格的评审。'
    assert body['prompt'] == ('请根据参考答案为回答打分。\n[问题]\nWhat is 2 + 3?\n[参考答案]\n5\n[回答]\nThe answer is 5\n\n'
                              '评分标准：\n- 10：完全正确且完整\n- 5：部分正确\n- 0：错误或未作答')
    assert body['format_instruction'] == (
        '\n\nReply with a single JSON object and no other text, containing these required keys (additional keys are '
        'allowed):\n- "reasoning": a string\n- "verdict": exactly one of "0" or "10" or "5"')
    assert body['full_prompt'] == body['prompt'] + body['format_instruction']


def test_render_matches_evalscope_runtime_prompt():
    """The prompt EvalScope builds from the compiled contract equals our render (no drift)."""
    from evalscope.metrics.judge.llm_judge import LLMJudge
    from evalscope_studio.scoring import judges
    contract = judges.contract(TEMPLATE)
    judge = LLMJudge(api_key='x', api_url='http://127.0.0.1:1/v1', model_id='m',
                     prompt_template=contract['prompt_template'], score_mapping=contract['score_mapping'],
                     score_type='pattern')
    runtime = judge.build_prompt(pred='P {gold}', gold='G', question='Q')
    assert runtime == judges.render(TEMPLATE, {'question': 'Q', 'pred': 'P {gold}', 'gold': 'G'})['prompt']


def test_judge_validation(api):
    resp = api.post('/judges', dict(TEMPLATE, prompt_template='{question} {gold}'))
    assert resp.status_code == 400 and error_of(resp)['code'] == 'judge.missing_pred'
    resp = api.post('/judges', dict(TEMPLATE, labels=TEMPLATE['labels'][:1]))
    assert error_of(resp)['details'][0]['path'] == 'labels'
    resp = api.post('/judges', dict(TEMPLATE, labels=[TEMPLATE['labels'][0]] * 2))
    assert error_of(resp)['details'][0]['path'] == 'labels.1.label'
    resp = api.post('/judges', dict(TEMPLATE, score_type='numeric'))
    assert error_of(resp)['details'][0] == {'path': 'labels', 'message': 'a numeric judge takes no labels',
                                            'file': None, 'line': None}
    resp = api.post('/judges', dict(TEMPLATE, labels=[{'label': 'x', 'score': 2}, {'label': 'y', 'score': 0}]))
    assert error_of(resp)['code'] == 'studio.invalid_request'
    assert error_of(resp)['details'][0]['path'] == 'labels.0.score'


def test_judge_crud_and_builtins(api):
    builtin = api.get('/judges').get_json()['items']
    assert [j['id'] for j in builtin] == ['builtin:strict-correctness', 'builtin:quality-0-1', 'builtin:three-level']
    assert builtin[0]['labels'] == [{'label': 'A', 'score': 1.0, 'description': 'CORRECT'},
                                    {'label': 'B', 'score': 0.0, 'description': 'INCORRECT'}]
    resp = api.post('/judges', dict(TEMPLATE, prompt_template=TEMPLATE['prompt_template'].replace('{gold}', '')))
    assert resp.status_code == 201
    jt = resp.get_json()
    assert jt['id'].startswith('jt_') and jt['revision'] == 1 and jt['builtin'] is False
    assert jt['warnings'] == [{'code': 'judge.missing_gold', 'message': 'requires_reference is set but the template '
                               'has no {gold}', 'params': {}}]
    got = api.get('/judges/' + jt['id']).get_json()
    assert 'warnings' not in got and got['labels'] == TEMPLATE['labels']
    upd = api.put('/judges/' + jt['id'], dict(TEMPLATE, revision=1))
    assert upd.status_code == 200 and upd.get_json()['revision'] == 2 and upd.get_json()['warnings'] == []
    assert api.put('/judges/builtin:three-level', dict(TEMPLATE, revision=1)).status_code == 409
    assert api.delete('/judges/' + jt['id']).status_code == 204
    assert api.delete('/judges/' + jt['id']).status_code == 404


@pytest.fixture
def fake_endpoint(dirs):
    fake = FakeOpenAI(api_key='sk-test')
    os.makedirs(os.path.join(dirs['lib'], 'endpoints'))
    os.makedirs(os.path.join(dirs['lib'], 'secrets'))
    json.dump({'id': 'ep_aaaaaaaaaa', 'name': 'fake', 'base_url': fake.url, 'key_mode': 'saved', 'headers': {}},
              open(os.path.join(dirs['lib'], 'endpoints', 'ep_aaaaaaaaaa.json'), 'w'))
    json.dump({'api_key': 'sk-test'}, open(os.path.join(dirs['lib'], 'secrets', 'ep_aaaaaaaaaa.json'), 'w'))
    yield fake
    fake.close()


JUDGE_MODEL = {'source': 'endpoint', 'endpoint_id': 'ep_aaaaaaaaaa', 'model': 'fake-judge'}


def test_judge_trial_scores_and_parse_failure(api, fake_endpoint):
    template = api.get('/judges/builtin:three-level').get_json()
    resp = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL, 'rows': [
        {'question': 'What is 2 + 3?', 'pred': 'The answer is 5', 'gold': '5'},
        {'question': 'Capital?', 'pred': 'Rome', 'gold': 'Paris'}]})
    results = resp.get_json()['results']
    assert [(r['index'], r['ok'], r['verdict'], r['score']) for r in results] == [(0, True, 'correct', 1.0),
                                                                                  (1, True, 'incorrect', 0.0)]
    assert results[0]['reasoning'] == 'fake judge: correct' and results[0]['error'] is None
    sent = fake_endpoint.requests[0]
    assert sent['headers']['Authorization'] == 'Bearer sk-test' and sent['body']['model'] == 'fake-judge'
    assert sent['body']['temperature'] == 0 and sent['body']['max_tokens'] == 4096
    assert sent['body']['messages'][-1]['content'].endswith('exactly one of "correct" or "incorrect" or "partial"')
    fake_endpoint.judge_reply = 'I think it is fine.'
    bad = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL,
                                    'rows': [{'question': 'q', 'pred': 'p', 'gold': 'g'}]}).get_json()['results'][0]
    assert bad['ok'] is False and bad['raw'] == 'I think it is fine.'
    assert bad['error'] == {'code': 'judge.parse_failed', 'message': 'no JSON object found in the reply', 'params': {}}


def test_judge_trial_numeric_and_endpoint_errors(api, fake_endpoint, dirs):
    template = api.get('/judges/builtin:quality-0-1').get_json()
    res = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL,
                                    'rows': [{'question': 'q', 'pred': 'p'}]}).get_json()['results'][0]
    assert (res['ok'], res['verdict'], res['score']) == (True, None, 0.8)
    json.dump({'api_key': 'wrong'}, open(os.path.join(dirs['lib'], 'secrets', 'ep_aaaaaaaaaa.json'), 'w'))
    res = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL,
                                    'rows': [{'question': 'q', 'pred': 'p'}]}).get_json()['results'][0]
    assert res['error'] == {'code': 'endpoint.unauthorized', 'message': 'HTTP 401 from /chat/completions',
                            'params': {'status': 401}}
    fake_endpoint.close()
    res = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL,
                                    'rows': [{'question': 'q', 'pred': 'p'}]}).get_json()['results'][0]
    assert res['error']['code'] == 'endpoint.unreachable'
    no_model = api.post('/judges/test', {'template': dict(template, default_judge_model=None),
                                         'rows': [{'question': 'q', 'pred': 'p'}]})
    assert no_model.status_code == 400 and error_of(no_model)['details'][0]['path'] == 'judge_model'
    too_many = api.post('/judges/test', {'template': template, 'judge_model': JUDGE_MODEL, 'rows': [{}] * 6})
    assert too_many.status_code == 400


# ------------------------------------------------------------------ python scorers


def test_scorer_crud_and_static_checks(api):
    body = {'name': 'exact_or_contains', 'description': 'd', 'report_metric': 'accuracy', 'code': SCORER_CODE,
            'examples': [{'sample': {'must': 'Paris'}, 'prediction': 'The answer is: Paris', 'extracted': 'Paris',
                          'reference': 'Paris'}]}
    resp = api.post('/scorers', body)
    assert resp.status_code == 201
    created = resp.get_json()
    assert {k: created[k] for k in ('name', 'description', 'report_metric', 'code', 'examples', 'used_by',
                                    'revision')} == {
        'name': 'exact_or_contains', 'description': 'd', 'report_metric': 'accuracy', 'code': SCORER_CODE,
        'examples': body['examples'], 'used_by': {'benchmarks': [], 'templates': []}, 'revision': 1}
    listed = api.get('/scorers').get_json()['items']
    assert len(listed) == 1 and 'code' not in listed[0]
    assert api.post('/scorers', body).status_code == 409
    cases = [
        (dict(body, name='s1', code='def score(a, b):\n    return 1\n'), 'scorer.invalid_code', 1),
        (dict(body, name='s2', code='x = 1\n'), 'scorer.invalid_code', None),
        (dict(body, name='s3', code='def score(a, b, c, d):\n  return (\n'), 'scorer.invalid_code', 2),
        (dict(body, name='s4', report_metric='score'), 'studio.invalid_request', None),
        (dict(body, name='s5', code='#' * (256 * 1024 + 1)), 'studio.too_large', None),
    ]
    for case, code, line in cases:
        resp = api.post('/scorers', case)
        err = error_of(resp)
        assert err['code'] == code, case['name']
        if line is not None:
            assert err['details'][0]['line'] == line and err['details'][0]['file'] == 'scorer.py'
    upd = api.put('/scorers/exact_or_contains', dict({k: v for k, v in body.items() if k != 'name'}, revision=1,
                                                     report_metric='normalized_score'))
    assert upd.status_code == 200 and upd.get_json()['revision'] == 2
    assert api.put('/scorers/exact_or_contains', dict({k: v for k, v in body.items() if k != 'name'},
                                                      revision=1)).status_code == 409
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING,
                     scoring={'extractor_id': None, 'metrics': [], 'scorer': 'exact_or_contains',
                              'judge_template_id': None})
    assert api.get('/scorers/exact_or_contains').get_json()['used_by'] == {'benchmarks': ['faq'], 'templates': []}
    resp = api.delete('/scorers/exact_or_contains')
    assert resp.status_code == 409 and error_of(resp)['params']['used_by'] == ['custom:faq']
    assert api.delete('/benchmarks/faq').status_code == 204
    assert api.delete('/scorers/exact_or_contains').status_code == 204
    assert api.get('/scorers/exact_or_contains').status_code == 404


def test_scorer_metric_replaces_the_same_benchmark_metric(api):
    """Not a 400 any more: the scorer's report metric replaces the listed one (api.md §9)."""
    api.post('/scorers', {'name': 'sc', 'report_metric': 'accuracy', 'code': SCORER_CODE})
    up = api.upload([('faq.jsonl', FAQ_JSONL)]).get_json()['upload_id']
    resp = api.post('/benchmarks', {'name': 'faq', 'kind': 'qa', 'upload_id': up, 'mapping': FAQ_MAPPING,
                                    'scoring': {'metrics': ['accuracy'], 'scorer': 'sc'}})
    assert resp.status_code == 201 and resp.get_json()['scoring']['metrics'] == []


def test_scorer_test_literal(api):
    resp = api.post('/scorers/test', {
        'code': 'def score(sample, prediction, extracted, reference):\n    return 1 / int(sample[\'n\'])\n',
        'rows': [{'sample': {'n': '2'}, 'prediction': 'x', 'extracted': 'x', 'reference': 'x'},
                 {'sample': {'n': '0'}, 'prediction': 'x', 'extracted': 'x', 'reference': 'x'}],
        'from_task': None})
    body = resp.get_json()
    assert resp.status_code == 200
    for row in body['results']:
        assert isinstance(row.pop('duration_ms'), float)
    tb = body['results'][1]['error'].pop('traceback')
    assert 'File "scorer.py", line 2, in score' in tb
    assert body == {'ok': True, 'load_error': None, 'results': [
        {'index': 0, 'ok': True, 'value': 0.5, 'reason': None, 'extra': {}, 'error': None},
        {'index': 1, 'ok': False, 'value': None, 'reason': None, 'extra': {},
         'error': {'type': 'ZeroDivisionError', 'message': 'division by zero', 'line': 2}}],
        'stdout': '', 'timed_out': False, 'summary': {'rows': 2, 'ok': 1, 'failed': 1, 'mean': 0.5},
        'rows': None}
    both = api.post('/scorers/test', {'code': 'x', 'rows': [], 'from_task': {'task_id': 'st-x', 'benchmark': 'b'}})
    assert both.status_code == 400
    neither = api.post('/scorers/test', {'code': 'x'})
    assert neither.status_code == 400 and error_of(neither)['details'][0]['path'] == 'rows'
