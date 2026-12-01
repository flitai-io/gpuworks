"""Plugins in the spawn child, end to end: real ``run_task`` against the fake OpenAI server.

Covers a field-mapped QA benchmark scored by a Python scorer (with an extractor and a failing row),
a CSV multiple-choice benchmark with answer extraction, an LLM judge template on the generic judge
path, resume with ``use_cache`` (no new requests), and then the results routes over these outputs.

    docker run --rm --network host -v $PWD:/src -w /src gpuworks/app-evalscope:1.14.0-r7 \
        sh -c 'pip install pytest && python -m pytest -q tests/studio_b'
"""

import csv
import io
import json
import os

import pytest

from conftest import (FAQ_JSONL, FAQ_MAPPING, FAQ_ROWS, QUIZ_CSV, QUIZ_MAPPING, SCORER_CODE, Api, create_benchmark,
                      make_app)
from e2e_support import metric, report, run_task_for
from fake_openai import FakeOpenAI
from test_benchmarks_api import error_of

T_QA = 'st-20261021-100000-0001'
T_JUDGE = 'st-20261021-100000-0002'
T_SECOND = 'st-20261021-100000-0003'
T_EXTRA = 'st-20261021-100000-0004'
ESSAY_JSONL = ('\n'.join(json.dumps(dict(r, sys='Answer in one word.')) for r in FAQ_ROWS) + '\n').encode()
PARTIAL_CODE = (
    'def score(sample, prediction, extracted, reference):\n'
    '    if extracted == reference:\n'
    '        return 1.0\n'
    '    return {"score": 0.25, "reason": f"picked {extracted}, expected {reference} ({sample[\'o1\']} first)"}\n'
)


def spec(name, refs, per_benchmark=None, judge=None, limit=None):
    return {'name': name, 'model': {'source': 'platform', 'model': 'fake-model'}, 'suite_id': None,
            'benchmarks': [{'ref': r, 'args': {}} for r in refs],
            'params': {'limit': limit, 'disable_thinking': True, 'max_tokens': 64, 'repeats': 1},
            'scoring': {'judge': judge, 'per_benchmark': per_benchmark or {}}, 'sandbox': {'enabled': False},
            'task_config_overrides': {}}


@pytest.fixture(scope='module')
def world(tmp_path_factory):
    tmp = tmp_path_factory.mktemp('e2e')
    mp = pytest.MonkeyPatch()
    mp.setenv('EVALSCOPE_STUDIO_DIR', str(tmp / 'studio'))
    mp.setenv('EVALSCOPE_OUTPUT_DIR', str(tmp / 'outputs'))
    mp.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    os.makedirs(tmp / 'outputs')
    fake = FakeOpenAI()
    client = make_app().test_client()
    api = Api(client)
    assert api.post('/scorers', {'name': 'exact_or_contains', 'report_metric': 'accuracy',
                                 'code': SCORER_CODE}).status_code == 201
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING,
                     scoring={'extractor_id': 'builtin:answer-is', 'metrics': [], 'scorer': 'exact_or_contains',
                              'judge_template_id': None})
    create_benchmark(api, 'quiz', 'mcq', [('quiz.csv', QUIZ_CSV)], QUIZ_MAPPING,
                     scoring={'extractor_id': 'builtin:answer-letter', 'metrics': [], 'scorer': None,
                              'judge_template_id': None})
    create_benchmark(api, 'faqj', 'qa', [('faq.jsonl', FAQ_JSONL)], dict(FAQ_MAPPING, subset=None),
                     scoring={'extractor_id': None, 'metrics': [], 'scorer': None,
                              'judge_template_id': 'builtin:three-level'})
    # The judge model is an external endpoint pointing at the same fake server.
    os.makedirs(tmp / 'studio' / 'endpoints')
    (tmp / 'studio' / 'endpoints' / 'ep_aaaaaaaaaa.json').write_text(
        '{"id": "ep_aaaaaaaaaa", "base_url": "%s", "key_mode": "none", "headers": {}}' % fake.url)
    judge = {'template_id': 'builtin:three-level', 'strategy': 'auto',
             'model': {'source': 'endpoint', 'endpoint_id': 'ep_aaaaaaaaaa', 'model': 'fake-judge'}}
    counts = {}
    run_task_for(T_QA, spec('qa + mcq', ['custom:faq', 'custom:quiz']), fake.url, created_offset=-30)
    counts['after_qa'] = dict(fake.counts)
    run_task_for(T_JUDGE, spec('judge', ['custom:faqj'], judge=judge), fake.url, created_offset=-20)
    counts['after_judge'] = dict(fake.counts)
    run_task_for(T_SECOND, spec('qa + mcq', ['custom:faq', 'custom:quiz'], limit=2), fake.url, created_offset=-10)
    assert api.post('/scorers', {'name': 'partial', 'report_metric': 'normalized_score',
                                 'code': PARTIAL_CODE}).status_code == 201
    create_benchmark(api, 'essay', 'qa', [('essay.jsonl', ESSAY_JSONL)],
                     dict(FAQ_MAPPING, subset=None, system={'field': 'sys'}),
                     scoring={'extractor_id': None, 'metrics': ['Rouge', 'BLEU'], 'scorer': None,
                              'judge_template_id': None})
    create_benchmark(api, 'quiz2', 'mcq', [('quiz.csv', QUIZ_CSV)], QUIZ_MAPPING,
                     scoring={'extractor_id': None, 'metrics': [], 'scorer': 'partial', 'judge_template_id': None})
    first_extra = len(fake.requests)
    run_task_for(T_EXTRA, spec('extra', ['custom:essay', 'custom:quiz2']), fake.url, created_offset=-5)
    counts['extra_requests'] = fake.requests[first_extra:]
    before_resume = dict(fake.counts)
    run_task_for(T_QA, spec('qa + mcq', ['custom:faq', 'custom:quiz']), fake.url, created_offset=-30, use_cache=True)
    counts['resume_delta'] = {k: fake.counts[k] - before_resume[k] for k in before_resume}
    yield {'api': api, 'fake': fake, 'counts': counts, 'lib': str(tmp / 'studio')}
    fake.close()
    mp.undo()


# ------------------------------------------------------------------ plugins in the child


def test_python_scorer_is_primary_with_extractor_and_excluded_row(world):
    rep = report(T_QA, 'fake-model', 'studio_faq')
    assert rep['primary_metric_identity'] == {'name': 'accuracy', 'aggregation': 'mean', 'dimensions': {}}
    acc = metric(rep, 'accuracy')
    # q1 "Paris" exact after answer-is extraction, q3 "Saturn" wrong, q2 raises -> excluded.
    assert acc['score'] == 0.5 and acc['num'] == 2
    assert metric(rep, 'contains_any')['semantics']['kind'] == 'quality'
    # The only "math" row was excluded, so the report has no math subset for this metric.
    assert {s['name'] for c in acc['categories'] for s in c['subsets']} == {'geo'}


def test_mcq_with_answer_extraction(world):
    rep = report(T_QA, 'fake-model', 'studio_quiz')
    acc = metric(rep, 'accuracy')
    # m1 "ANSWER: B" right, m2 thinking stripped then "ANSWER: A" right, m3 "ANSWER: C" wrong.
    assert round(acc['score'], 4) == 0.6667 and acc['num'] == 3


def test_llm_judge_template_applies(world):
    rep = report(T_JUDGE, 'fake-model', 'studio_faqj')
    assert round(rep['metrics'][0]['score'], 4) == 0.6667
    assert rep['judge_summary']['judge_models'] == ['fake-judge'] and rep['judge_summary']['scored'] == 3
    judged = world['counts']['after_judge']['judge'] - world['counts']['after_qa']['judge']
    assert judged == 3
    sent = [r['body']['messages'][-1]['content'] for r in world['fake'].requests if r['kind'] == 'judge']
    assert all('- correct：正确：结论与参考答案一致' in s for s in sent)
    assert any('[参考答案]\nParis\n' in s for s in sent)


def test_resume_with_use_cache_sends_no_requests(world):
    assert world['counts']['resume_delta'] == {'model': 0, 'judge': 0}
    assert metric(report(T_QA, 'fake-model', 'studio_faq'), 'accuracy')['score'] == 0.5


def test_rouge_bleu_primary_and_per_row_system(world):
    rep = report(T_EXTRA, 'fake-model', 'studio_essay')
    assert rep['primary_metric_identity'] == {'name': 'rouge', 'aggregation': 'mean',
                                              'dimensions': {'statistic': 'recall', 'variant': 'l'}}
    if nltk_tokenizer_available():
        assert {m['identity']['name'] for m in rep['metrics']} == {'rouge', 'bleu'}
    else:
        # BLEU needs NLTK's punkt_tab data, which the 1.14.0-r3 image lacks: the sample is "degraded"
        # with the reason in the score metadata, Rouge still counts.
        assert {m['identity']['name'] for m in rep['metrics']} == {'rouge'}
        sample = world['api'].get(f'/tasks/{T_EXTRA}/samples?benchmark=custom:essay').get_json()['items'][0]
        assert sample['score']['status'] == 'degraded' and 'punkt_tab' in sample['score']['metadata']['BLEU']
    essay = [r['body']['messages'] for r in world['counts']['extra_requests'] if 'Answer in one word.' in str(r)]
    assert len(essay) == 3
    assert all(m[0] == {'role': 'system', 'content': 'Answer in one word.'} for m in essay)
    assert essay[0][1]['content'].startswith('请简要回答：')


def nltk_tokenizer_available():
    import nltk
    try:
        nltk.data.find('tokenizers/punkt_tab/english/')
        return True
    except LookupError:
        return False


def test_mcq_with_python_scorer(world):
    rep = report(T_EXTRA, 'fake-model', 'studio_quiz2')
    assert rep['primary_metric_identity']['name'] == 'normalized_score'
    # m1, m2 right (1.0), m3 wrong (0.25)
    assert metric(rep, 'normalized_score')['score'] == 0.75
    item = world['api'].get(f'/tasks/{T_EXTRA}/samples?benchmark=custom:quiz2&only_wrong=1').get_json()['items']
    assert [i['sample_id'] for i in item] == ['m3']
    assert item[0]['score']['explanation'] == 'picked C, expected B (4 first)' and item[0]['extracted'] == 'C'


def test_snapshot_is_what_the_child_reads(world):
    snap = os.path.join(os.environ['EVALSCOPE_OUTPUT_DIR'], T_QA, 'studio_snapshot')
    assert sorted(os.listdir(snap)) == ['benchmarks', 'extractors', 'manifest.json', 'scorers']
    from evalscope_studio.plugins.snapshot import library_drift, read_manifest, revisions
    manifest = read_manifest(snap)
    assert manifest['benchmarks'] == {'faq': {'revision': 1, 'scorer': 'exact_or_contains'},
                                      'quiz': {'revision': 1, 'scorer': None}}
    assert revisions(manifest)['extractors'] == {'builtin:answer-is': 1, 'builtin:answer-letter': 1}
    assert library_drift(revisions(manifest)) == []


def test_builtin_benchmark_scorer_becomes_diagnostic_metric(world):
    from e2e_support import compile_spec
    cfg, errors, warnings = compile_spec(spec('x', ['builtin:gsm8k'], per_benchmark={
        'builtin:gsm8k': {'extractor_id': 'builtin:last-number', 'metrics': None, 'scorer': 'exact_or_contains'}}),
        'http://x/v1')
    assert errors == []
    assert cfg['dataset_args']['gsm8k']['metric_list'][-1] == 'studio_scorer_exact_or_contains'
    assert list(cfg['dataset_args']['gsm8k']['filters']) == ['remove_until', 'regex', 'studio_normalize_number']
    assert warnings[0]['code'] == 'spec.scorer_diagnostic'


def test_compile_hook_errors(world):
    from evalscope_studio.plugins.compile_hooks import benchmark_entry, judge_entry
    entry = benchmark_entry('custom:faq', {'filters': {}, 'bogus': 1}, {'extractor_id': 'builtin:boxed'}, 'b[0]')
    assert [e['code'] for e in entry['errors']] == ['studio.invalid_request', 'spec.conflicting_fields']
    assert benchmark_entry('custom:nope', {}, None, 'b[1]')['errors'][0]['code'] == 'spec.unknown_benchmark'
    entry = benchmark_entry('custom:faq', {}, {'metrics': ['BLEU']}, 'b[0]')
    assert entry['dataset_args']['metric_list'] == ['BLEU', 'accuracy'] and entry['samples_per_subset'] == {
        'geo': 2, 'math': 1}
    assert judge_entry({'template_id': 'jt_nope'}, [])['errors'][0]['code'] == 'spec.unknown_ref'
    no_model = judge_entry({'template_id': 'builtin:three-level'}, ['builtin:gsm8k', 'builtin:mt_bench'])
    assert no_model['errors'][0]['code'] == 'spec.judge_required'
    # gsm8k uses the generic judge path; mt_bench has its own judge prompt.
    assert no_model['warnings'] == [{'code': 'spec.judge_not_customizable', 'message': 'mt_bench uses its own '
                                     'judge prompt; the template does not apply to it',
                                     'params': {'ref': 'builtin:mt_bench'}}]
    from_benchmark = judge_entry(None, ['custom:faq', 'custom:faqj'])
    assert from_benchmark['judge']['contract']['score_mapping'] == {'correct': 1.0, 'partial': 0.5, 'incorrect': 0.0}
    assert from_benchmark['errors'][0]['code'] == 'spec.judge_required'
    assert judge_entry(None, ['custom:faq'])['judge'] is None


def test_scorer_report_metric_is_listed_once(world, tmp_path):
    """A scorer reporting a metric the benchmark already lists replaces it instead of doubling it."""
    from evalscope.api.registry import BENCHMARK_REGISTRY
    from evalscope_studio.plugins.compile_hooks import benchmark_entry
    from evalscope_studio.plugins.register import register_custom_benchmark, with_metric
    # faq is scored by exact_or_contains, whose report metric is accuracy.
    assert benchmark_entry('custom:faq', {}, {'metrics': ['accuracy']}, 'b[0]')['dataset_args'][
        'metric_list'] == ['accuracy']
    assert benchmark_entry('custom:faq', {}, {'metrics': ['acc', 'BLEU']}, 'b[0]')['dataset_args'][
        'metric_list'] == ['BLEU', 'accuracy']
    diag = benchmark_entry('builtin:gsm8k', {'metric_list': ['acc', 'studio_scorer_exact_or_contains']},
                           {'scorer': 'exact_or_contains'}, 'b[0]')
    assert diag['dataset_args']['metric_list'] == ['acc', 'studio_scorer_exact_or_contains']
    assert with_metric([{'accuracy': {'numeric': True}}, 'BLEU'], 'accuracy') == ['BLEU', 'accuracy']
    data = tmp_path / 'data'
    data.mkdir()
    (data / 'default.jsonl').write_text('{"id": "1", "input": "q", "target": "a"}\n')
    spec_ = {'name': 'dupcheck', 'kind': 'qa', 'scoring': {'metrics': ['accuracy', 'BLEU']}, 'prompt': {}}
    try:
        name = register_custom_benchmark(spec_, str(data), scorer=lambda *a: 1.0, scorer_metric='accuracy')
        assert BENCHMARK_REGISTRY[name].metric_list == ['BLEU', 'accuracy']
    finally:
        BENCHMARK_REGISTRY.pop('studio_dupcheck', None)


# ------------------------------------------------------------------ results routes


def test_task_results(world):
    api = world['api']
    resp = api.get(f'/tasks/{T_QA}/results')
    assert resp.status_code == 200, resp.data
    body = resp.get_json()
    assert body['task_id'] == T_QA and body['status'] == 'completed' and body['model_id'] == 'fake-model'
    faq, quiz = body['benchmarks']
    assert faq['ref'] == 'custom:faq' and faq['dataset'] == 'studio_faq' and faq['pretty_name'] == 'FAQ'
    assert faq['primary'] == {'name': 'accuracy', 'aggregation': 'mean', 'score': 0.5, 'display': '50.0%', 'num': 2,
                              'semantics': {'kind': 'quality', 'direction': 'higher_is_better',
                                            'display_kind': 'percent', 'display_multiplier': 100.0,
                                            'display_unit': '%', 'display_precision': 1, 'metric_name': 'Accuracy'}}
    assert faq['counts'] == {'scored': 2, 'excluded': 1, 'degraded': 0, 'scorer_errors': 1}
    assert faq['metrics'][0]['subsets'] == [{'name': 'geo', 'score': 0.5, 'num': 2}]
    assert quiz['counts'] == {'scored': 3, 'excluded': 0, 'degraded': 0, 'scorer_errors': 0}
    # A run resumed entirely from cache has no perf summary (EvalScope keeps no latency for cached rows).
    assert faq['perf'] is None
    assert body['headline']['benchmarks_scored'] == 2 and body['headline']['display'] == '58.3%'
    assert body['headline']['previous'] is None
    second = api.get(f'/tasks/{T_SECOND}/results').get_json()
    assert set(second['benchmarks'][0]['perf']) == {'avg_latency_s', 'avg_output_tokens', 'total_tokens'}
    assert second['benchmarks'][0]['perf']['total_tokens'] == 45  # limit 2 per subset: geo 2 + math 1, 15 each
    assert second['headline']['previous']['task_id'] == T_QA
    assert error_of(api.get('/tasks/st-20261021-100000-9999/results'))['code'] == 'studio.not_found'
    assert api.get('/tasks/bogus/results').status_code == 404


def test_samples_filters_and_detail(world):
    api = world['api']
    page = api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&sort=index').get_json()
    assert page['total'] == 3 and page['subsets'] == ['geo', 'math']
    geo1 = next(i for i in page['items'] if i['sample_id'] == 'q3')
    assert geo1['input_messages'] == [{'role': 'user', 'content': '请简要回答：Which is the largest planet?'}]
    assert geo1['output'] == 'I believe the answer is: Saturn' and geo1['extracted'] == 'Saturn'
    assert geo1['reference'] == 'Jupiter'
    assert geo1['score'] == {'main_name': 'accuracy', 'main_value': 0.0,
                             'values': {'accuracy': 0.0, 'contains_any': 0.0}, 'status': 'success',
                             'explanation': 'exact=False', 'judge': None, 'metadata': {}}
    assert geo1['source_row'] == {'qid': 'q3', 'prompt': 'Which is the largest planet?', 'gold': 'Jupiter',
                                  'topic': 'geo', 'must': 'Jupiter'}
    assert set(geo1['perf']) == {'latency_s', 'input_tokens', 'output_tokens'}
    wrong = api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&only_wrong=1').get_json()
    assert [i['sample_id'] for i in wrong['items']] == ['q3']
    excluded = api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&status=excluded').get_json()['items']
    assert [i['sample_id'] for i in excluded] == ['q2']
    assert excluded[0]['score']['metadata'] == {'scorer_error': 'ValueError: cannot score q2'}
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&q=PARIS').get_json()['total'] == 1
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&subset=math').get_json()['total'] == 1
    judged = api.get(f'/tasks/{T_JUDGE}/samples?benchmark=custom:faqj').get_json()['items'][0]
    assert judged['score']['judge']['verdict'] in ('correct', 'incorrect')
    assert judged['score']['judge']['model'] == 'fake-judge' and 'judge_attempts' not in judged['score']['metadata']
    one = api.get(f'/tasks/{T_QA}/samples/custom%3Afaq/geo/{geo1["index"]}').get_json()
    assert one['sample_id'] == 'q3' and one['messages'][-1]['role'] == 'assistant' and 'agent_trace' in one
    assert api.get(f'/tasks/{T_QA}/samples/custom%3Afaq/geo/99').status_code == 404


def test_sample_errors(world):
    api = world['api']
    assert error_of(api.get(f'/tasks/{T_QA}/samples'))['code'] == 'result.benchmark_required'
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=builtin:gsm8k').status_code == 404
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&sort=weird').status_code == 400
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&only_wrong=maybe').status_code == 400
    assert api.get(f'/tasks/{T_QA}/samples?benchmark=custom:faq&page_size=101').status_code == 400


def test_compare_matrix_and_samples(world):
    api = world['api']
    body = api.get(f'/compare?tasks={T_QA},{T_SECOND},{T_JUDGE}').get_json()
    assert [t['task_id'] for t in body['tasks']] == [T_QA, T_SECOND, T_JUDGE]
    assert [r['ref'] for r in body['rows']] == ['custom:faq', 'custom:quiz', 'custom:faqj']
    faq = body['rows'][0]
    assert faq['metric'] == 'accuracy' and faq['display_kind'] == 'percent'
    assert faq['cells'][2] == {'task_id': T_JUDGE, 'score': None, 'num': 0, 'best': False}
    assert {w['code'] for w in body['warnings']} == {'result.config_differs', 'result.no_common_benchmark'}
    differ = next(w for w in body['warnings'] if w['code'] == 'result.config_differs')
    assert differ['params']['fields'] == ['params.limit', 'scoring']
    diff = api.get(f'/compare/samples?tasks={T_QA},{T_SECOND}&benchmark=custom:quiz&diff=all').get_json()
    assert diff['total'] == 2 and diff['items'][0]['cells'][0]['task_id'] == T_QA
    assert api.get(f'/compare?tasks={T_QA}').status_code == 400
    many = ','.join(f'st-20261021-100000-{i:04d}' for i in range(9))
    assert error_of(api.get(f'/compare?tasks={many}'))['code'] == 'result.too_many_tasks'
    assert api.get(f'/compare/samples?tasks={T_QA},{T_SECOND}&benchmark=custom:quiz&diff=odd').status_code == 400


def read_csv(resp):
    assert resp.data.startswith('﻿'.encode())
    return list(csv.reader(io.StringIO(resp.data.decode('utf-8-sig'))))


def test_csv_exports(world):
    api = world['api']
    resp = api.get(f'/tasks/{T_QA}/export.csv?what=summary')
    assert resp.headers['Content-Disposition'] == f'attachment; filename="{T_QA}-summary.csv"'
    rows = read_csv(resp)
    assert rows[0] == ['benchmark', 'subset', 'metric', 'aggregation', 'score', 'num']
    assert ['custom:faq', '', 'accuracy', 'mean', '0.5', '2'] in rows
    samples = read_csv(api.get(f'/tasks/{T_QA}/export.csv?what=samples&benchmark=custom:faq&only_wrong=1'))
    assert samples[0] == ['benchmark', 'subset', 'index', 'sample_id', 'input', 'output', 'extracted', 'reference',
                          'main_metric', 'main_value', 'status', 'explanation', 'row.qid', 'row.prompt', 'row.gold',
                          'row.topic', 'row.must']
    assert len(samples) == 2 and samples[1][3] == 'q3' and samples[1][-1] == 'Jupiter'
    cmp = read_csv(api.get(f'/compare/export.csv?tasks={T_QA},{T_SECOND}'))
    assert cmp[0] == ['benchmark', 'subset', 'metric', T_QA, T_SECOND]
    assert cmp[1] == ['', '', 'task', 'qa + mcq (fake-model)', 'qa + mcq (fake-model)']
    assert cmp[2][:3] == ['custom:faq', '', 'accuracy']
    assert api.get(f'/tasks/{T_QA}/export.csv?what=other').status_code == 400
    missing = api.get(f'/tasks/{T_QA}/export.csv?what=samples')
    assert missing.status_code == 400 and error_of(missing)['code'] == 'result.benchmark_required'


def test_scorer_dry_run_from_task(world):
    api = world['api']
    body = api.post('/scorers/test', {'code': SCORER_CODE, 'from_task': {
        'task_id': T_QA, 'benchmark': 'custom:faq', 'subset': None, 'limit': 20, 'only_wrong': False}}).get_json()
    assert body['summary'] == {'rows': 3, 'ok': 2, 'failed': 1, 'mean': 0.5}
    # the rows taken from the task come back, one per result, in the scorer's argument shape
    assert len(body['rows']) == 3 and set(body['rows'][0]) == {'sample', 'prediction', 'extracted', 'reference'}
    assert body['rows'][0]['sample']['qid'] == 'q1' and body['rows'][0]['reference'] == 'Paris'
    failed = [r for r in body['results'] if not r['ok']]
    assert len(failed) == 1 and failed[0]['error']['message'] == 'cannot score q2'
