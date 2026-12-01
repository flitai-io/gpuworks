"""Structured output and tool calls end to end: real ``run_task`` in the spawn child (api.md §13).

One engine supports ``response_format`` and tools, another rejects ``response_format`` (the run falls
back to asking for JSON in the prompt); the results routes then read what the child wrote.

    docker run --rm --network host -v $PWD:/src -w /src gpuworks/evalscope:1.14.0-r4 \
        sh -c 'pip install pytest && python -m pytest -q tests/studio_b/test_structured_e2e.py'
"""

import json
import os

import pytest

from conftest import FAQ_JSONL, FAQ_MAPPING, QUIZ_CSV, QUIZ_MAPPING, Api, create_benchmark, make_app
from e2e_support import metric, report, run_task_for
from fake_structured_openai import RF_ERROR, FakeStructuredOpenAI
from test_structured_api import TOOL_JSONL, TOOL_MAPPING

T_OK = 'st-20261021-110000-0001'
T_FALLBACK = 'st-20261021-110000-0002'
T_PROMPT = 'st-20261021-110000-0003'
NAME_SCORER = {'type': 'fields', 'fields': [{'path': 'answer', 'compare': 'exact', 'normalize': 'trim_lower'}]}


def spec(name, refs, per_benchmark=None):
    return {'name': name, 'model': {'source': 'platform', 'model': 'fake-model'}, 'suite_id': None,
            'benchmarks': [{'ref': r, 'args': {}} for r in refs],
            'params': {'limit': None, 'disable_thinking': True, 'max_tokens': 64, 'repeats': 1},
            'scoring': {'judge': None, 'per_benchmark': per_benchmark or {}}, 'sandbox': {'enabled': False},
            'task_config_overrides': {}}


@pytest.fixture(scope='module')
def world(tmp_path_factory):
    tmp = tmp_path_factory.mktemp('structured')
    mp = pytest.MonkeyPatch()
    mp.setenv('EVALSCOPE_STUDIO_DIR', str(tmp / 'studio'))
    mp.setenv('EVALSCOPE_OUTPUT_DIR', str(tmp / 'outputs'))
    os.makedirs(tmp / 'outputs')
    ok, reject = FakeStructuredOpenAI(), FakeStructuredOpenAI(json_mode='reject')
    mp.setenv('EVALSCOPE_DEFAULT_API_URL', ok.url)
    api = Api(make_app().test_client())
    create_benchmark(api, 'quizj', 'mcq', [('quiz.csv', QUIZ_CSV)], QUIZ_MAPPING,
                     scoring={'structured': {'mode': 'json_schema'}})
    create_benchmark(api, 'faqj', 'qa', [('faq.jsonl', FAQ_JSONL)], dict(FAQ_MAPPING, subset=None),
                     scoring={'structured': {'mode': 'json_schema', 'scorer': NAME_SCORER}})
    create_benchmark(api, 'calls', 'tool_call', [('tools.jsonl', TOOL_JSONL)], TOOL_MAPPING)
    run_task_for(T_OK, spec('ok', ['custom:quizj', 'custom:faqj', 'custom:calls'],
                            {'custom:calls': {'tool_call': {'allow_extra_args': True}}}), ok.url, created_offset=-30)
    ok_requests = list(ok.requests)
    run_task_for(T_FALLBACK, spec('fallback', ['custom:quizj', 'custom:faqj']), reject.url, created_offset=-20)
    reject_requests = list(reject.requests)
    run_task_for(T_PROMPT, spec('prompt', ['custom:quizj'], {'custom:quizj': {'structured': {'mode': 'json_prompt'}}}),
                 ok.url, created_offset=-10)
    prompt_requests = ok.requests[len(ok_requests):]
    before = len(ok.requests)
    run_task_for(T_OK, spec('ok', ['custom:quizj', 'custom:faqj', 'custom:calls'],
                            {'custom:calls': {'tool_call': {'allow_extra_args': True}}}), ok.url, created_offset=-30,
                 use_cache=True)
    resumed = len(ok.requests) - before
    yield {'api': api, 'ok': ok_requests, 'reject': reject_requests, 'prompt': prompt_requests, 'resumed': resumed}
    ok.close()
    reject.close()
    mp.undo()


def samples(api, task, ref, **query):
    q = '&'.join(f'{k}={v}' for k, v in query.items())
    resp = api.get(f'/tasks/{task}/samples?benchmark={ref}&page_size=50&{q}')
    assert resp.status_code == 200, resp.get_json()
    return resp.get_json()['items']


# ------------------------------------------------------------------ constrained


def test_constrained_mcq_scores_from_the_answer_field(world):
    acc = metric(report(T_OK, 'fake-model', 'studio_quizj'), 'accuracy')
    assert round(acc['score'], 4) == 0.6667 and acc['num'] == 3  # m3 "C" is wrong (6 legs = B)
    items = samples(world['api'], T_OK, 'custom:quizj')
    checks = [it['score']['metadata']['structured'] for it in items]
    assert [c['mode'] for c in checks] == ['constrained'] * 3
    assert [(it['extracted'], c['ok'], c['category']) for it, c in zip(items, checks)] == [
        ('B', True, None), ('A', True, None), ('C', False, 'wrong_answer')]
    assert checks[0]['parsed'] == {'reasoning': 'thinking about boiling point', 'answer': 'B'}
    assert checks[0]['parse_how'] == 'direct' and checks[0]['expected'] == 'B'


def test_requests_carry_response_format_and_instruction(world):
    bodies = [r['body'] for r in world['ok'] if 'response_format' in r['body']]
    probe, real = bodies[0], bodies[1:]
    assert probe['response_format']['json_schema']['schema']['properties'] == {'ok': {'type': 'boolean'}}
    quiz = next(b for b in real if 'boiling point' in json.dumps(b['messages']))
    assert quiz['response_format'] == {'type': 'json_schema', 'json_schema': {'name': 'studio_answer', 'strict': True,
                                                                             'schema': {
        'type': 'object', 'properties': {'reasoning': {'type': 'string'},
                                         'answer': {'type': 'string', 'enum': ['A', 'B', 'C']}},
        'required': ['reasoning', 'answer'], 'additionalProperties': False}}}
    prompt = quiz['messages'][-1]['content']
    assert 'Reply with a single JSON object' in prompt
    # the stock template's "ANSWER: X" instruction is left out (it contradicts the JSON reply)
    assert prompt.startswith('Answer the following multiple choice question.\n\nWhat is the boiling point')
    assert 'A) 90\nB) 100\nC) 110' in prompt and 'ANSWER' not in prompt
    # one probe per structured benchmark
    assert sum(1 for b in bodies if '"ok"' in json.dumps(b['response_format'])) == 2


def test_json_field_scorer_is_the_metric(world):
    rep = report(T_OK, 'fake-model', 'studio_faqj')
    assert round(metric(rep, 'accuracy')['score'], 4) == 0.6667
    assert metric(rep, 'normalized_score') is not None
    items = samples(world['api'], T_OK, 'custom:faqj')
    planet = next(it for it in items if it['sample_id'] == 'q3')
    check = planet['score']['metadata']['structured']
    assert check['category'] == 'field_mismatch' and check['errors'][0]['expected'] == 'Jupiter'
    assert check['errors'][0]['actual'] == 'Saturn' and planet['score']['main_name'] == 'accuracy'


def test_tool_calls_scored_with_per_task_override(world):
    acc = metric(report(T_OK, 'fake-model', 'studio_calls'), 'accuracy')
    assert acc['score'] == 0.5 and acc['num'] == 6
    items = samples(world['api'], T_OK, 'custom:calls')
    got = {it['sample_id']: it['score']['metadata']['structured']['category'] for it in items}
    assert got == {'t1': None, 't2': 'wrong_arguments', 't3': None, 't4': 'unexpected_call', 't5': 'wrong_function',
                   't6': None}
    t1 = next(it for it in items if it['sample_id'] == 't1')
    assert t1['score']['metadata']['structured']['actual_calls'] == [
        {'name': 'get_weather', 'arguments': {'city': 'Paris', 'unit': 'celsius'}}]
    assert json.loads(t1['extracted']) == [{'name': 'get_weather', 'arguments': {'city': 'Paris', 'unit': 'celsius'}}]
    sent = next(r['body'] for r in world['ok'] if 'tools' in r['body'] and 'Paris' in json.dumps(r['body']['messages']))
    assert sent['tool_choice'] == 'auto' and [t['function']['name'] for t in sent['tools']] == ['get_weather',
                                                                                                 'get_time']
    assert sent['tools'][1]['function']['description'] == ''


def test_summary_and_category_filter(world):
    api = world['api']
    body = api.get(f'/tasks/{T_OK}/structured?benchmark=custom:calls').get_json()
    assert body == {'task_id': T_OK, 'benchmark': 'custom:calls', 'kind': 'tool_call', 'total': 6, 'checked': 6,
                    'passed': 3, 'failed': 3, 'parse_failures': 0, 'modes': {'tools': 6},
                    'categories': {'wrong_arguments': 1, 'unexpected_call': 1, 'wrong_function': 1},
                    'fallback_reasons': []}
    only = samples(api, T_OK, 'custom:calls', error_category='unexpected_call')
    assert [it['sample_id'] for it in only] == ['t4']
    quiz = api.get(f'/tasks/{T_OK}/structured?benchmark=custom:quizj').get_json()
    assert quiz['kind'] == 'json' and quiz['modes'] == {'constrained': 3} and quiz['categories'] == {
        'wrong_answer': 1}
    assert api.get(f'/tasks/{T_OK}/structured').status_code == 400


def test_resume_reuses_everything(world):
    assert world['resumed'] == 0
    quiz = world['api'].get(f'/tasks/{T_OK}/structured?benchmark=custom:quizj').get_json()
    assert quiz['modes'] == {'constrained': 3}


# ------------------------------------------------------------------ fallback and prompt-only


def test_rejected_response_format_falls_back_to_the_prompt(world):
    bodies = [r for r in world['reject']]
    assert [r['status'] for r in bodies if 'response_format' in r['body']] == [400, 400]  # the two probes only
    assert all('response_format' not in r['body'] for r in bodies[1:] if r['status'] == 200)
    acc = metric(report(T_FALLBACK, 'fake-model', 'studio_quizj'), 'accuracy')
    assert round(acc['score'], 4) == 0.6667
    body = world['api'].get(f'/tasks/{T_FALLBACK}/structured?benchmark=custom:quizj').get_json()
    assert body['modes'] == {'prompt_fallback': 3} and body['fallback_reasons'] == [RF_ERROR]
    items = samples(world['api'], T_FALLBACK, 'custom:quizj')
    assert {it['score']['metadata']['structured']['parse_how'] for it in items} == {'fenced'}


def test_parse_failures_are_counted(world):
    body = world['api'].get(f'/tasks/{T_FALLBACK}/structured?benchmark=custom:faqj').get_json()
    assert body['parse_failures'] == 1 and body['categories'] == {'invalid_json': 1}
    assert body['passed'] == 2 and body['failed'] == 1
    assert round(metric(report(T_FALLBACK, 'fake-model', 'studio_faqj'), 'accuracy')['score'], 4) == 0.6667


def test_prompt_only_mode_never_sends_response_format(world):
    assert world['prompt'] and all('response_format' not in r['body'] for r in world['prompt'])
    body = world['api'].get(f'/tasks/{T_PROMPT}/structured?benchmark=custom:quizj').get_json()
    assert body['modes'] == {'prompt': 3}


# ------------------------------------------------------------------ built-in multiple choice


def test_builtin_multiple_choice_adapter_is_patched_in_the_child_registry():
    from evalscope.api.registry import BENCHMARK_REGISTRY
    from evalscope_studio.plugins import structured
    assert structured.builtin_supported('arc') and not structured.builtin_supported('gsm8k')
    assert structured.builtin_is_tool_call('general_fc') and not structured.builtin_is_tool_call('arc')
    meta = BENCHMARK_REGISTRY.get('arc')
    original = meta.data_adapter
    try:
        assert structured.patch_builtin('arc', {'mode': 'json_prompt'}) is True
        patched = meta.data_adapter
        assert issubclass(patched, structured.StructuredMixin) and issubclass(patched, original)
        assert patched.studio_kind == 'mcq' and patched._studio_settings().mode == 'json_prompt'
        structured.patch_builtin('arc', {'mode': 'json_prompt'})
        assert meta.data_adapter is patched  # idempotent
        assert structured.patch_builtin('gsm8k', {}) is False
    finally:
        meta.data_adapter = original
