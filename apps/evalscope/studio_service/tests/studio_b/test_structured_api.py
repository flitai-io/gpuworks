"""Routes and library checks of structured output and tool calls (api.md §13), against the fake engine."""

import json

import pytest

from conftest import QUIZ_CSV, QUIZ_MAPPING, create_benchmark
from fake_structured_openai import AUTO_TOOL_ERROR, RF_ERROR, FakeStructuredOpenAI
from test_benchmarks_api import error_of

PLATFORM = {'source': 'platform', 'model': 'fake-model'}
TOOLS = [{'type': 'function', 'function': {'name': 'get_weather', 'description': 'Weather of a city',
                                           'parameters': {'type': 'object', 'properties': {
                                               'city': {'type': 'string'},
                                               'unit': {'type': 'string', 'enum': ['celsius', 'fahrenheit']}},
                                               'required': ['city']}}},
         {'type': 'function', 'function': {'name': 'get_time', 'parameters': {
             'type': 'object', 'properties': {'timezone': {'type': 'string'}}}}}]
TOOL_ROWS = [
    {'id': 't1', 'question': 'What is the weather in Paris?', 'tools': TOOLS,
     'tool_calls': [{'name': 'get_weather', 'arguments': {'city': 'Paris'}}]},
    {'id': 't2', 'question': 'What is the weather in Tokyo in fahrenheit?', 'tools': json.dumps(TOOLS),
     'tool_calls': json.dumps([{'type': 'function', 'function': {
         'name': 'get_weather', 'arguments': '{"city": "Tokyo", "unit": "fahrenheit"}'}}])},
    {'id': 't3', 'question': 'Say hello to me', 'tools': TOOLS, 'tool_calls': [], 'should_call': False},
    {'id': 't4', 'question': 'What time is it? Just guess, do not use tools.', 'tools': TOOLS, 'tool_calls': None,
     'should_call': 'no'},
    {'id': 't5', 'question': 'Please convert 100 USD to EUR', 'tools': TOOLS,
     'tool_calls': [{'name': 'get_time', 'arguments': {'timezone': 'UTC'}}]},
    {'id': 't6', 'question': 'Weather in Berlin and Rome?', 'tools': TOOLS,
     'tool_calls': [{'name': 'get_weather', 'arguments': {'city': 'Berlin'}},
                    {'name': 'get_weather', 'arguments': {'city': 'Rome'}}]},
]
TOOL_JSONL = ('\n'.join(json.dumps(r) for r in TOOL_ROWS) + '\n').encode()
TOOL_MAPPING = {'input': {'field': 'question'}, 'tools': {'field': 'tools'}, 'tool_calls': {'field': 'tool_calls'},
                'should_call': {'field': 'should_call'}, 'id': {'field': 'id'}}


@pytest.fixture
def engine(monkeypatch):
    fake = FakeStructuredOpenAI()
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', fake.url)
    yield fake
    fake.close()


# ------------------------------------------------------------------ catalog and try-out


def test_scorer_catalog(api):
    body = api.get('/catalog/structured-scorers').get_json()
    assert [i['type'] for i in body['items']] == ['json_valid', 'json_schema', 'fields', 'tool_call']
    assert body['items'][3]['kind'] == 'tool_call' and set(body['items'][0]['name']) == {'zh', 'en'}
    codes = [c['code'] for c in body['error_categories']]
    assert codes[:4] == ['invalid_json', 'schema_mismatch', 'missing_field', 'field_mismatch']
    assert 'unexpected_call' in codes and 'request_error' in codes


def test_try_out_json_rows(api):
    body = {'kind': 'json', 'benchmark_kind': 'mcq',
            'structured': {'scorer': None},
            'rows': [{'output': '```json\n{"reasoning": "r", "answer": "B"}\n```', 'reference': 'B',
                      'choices': ['x', 'y']},
                     {'output': '{"reasoning": "r", "answer": "A"}', 'reference': 'B', 'choices': ['x', 'y']},
                     {'output': 'ANSWER: B', 'reference': 'B'}]}
    resp = api.post('/structured/test', body)
    assert resp.status_code == 200, resp.get_json()
    out = resp.get_json()
    assert [(r['index'], r['ok'], r['category'], r['parse_how']) for r in out['results']] == [
        (0, True, None, 'fenced'), (1, False, 'wrong_answer', 'direct'), (2, False, 'invalid_json', None)]
    assert out['results'][0]['answer_text'] == 'B' and out['results'][0]['mode'] == 'trial'
    assert out['summary'] == {'rows': 3, 'passed': 1, 'failed': 2, 'categories': {'wrong_answer': 1,
                                                                                  'invalid_json': 1}}


def test_try_out_field_scorer_and_tool_rows(api):
    fields = {'type': 'fields', 'fields': [{'path': 'city', 'compare': 'exact', 'normalize': 'trim_lower'},
                                           {'path': 'temp', 'compare': 'number', 'tolerance': 1}]}
    out = api.post('/structured/test', {'kind': 'json', 'structured': {'scorer': fields}, 'rows': [
        {'output': '{"city": "PARIS", "temp": 20.5}', 'reference': '{"city": "Paris", "temp": 21}'}]}).get_json()
    assert out['results'][0]['ok'] is True and out['results'][0]['partial'] == 1.0
    out = api.post('/structured/test', {'kind': 'tool_call', 'tool_call': {'order': 'strict'}, 'rows': [
        {'tool_calls': [{'name': 'get_weather', 'arguments': {'city': 'Paris'}}],
         'expected_calls': [{'name': 'get_weather', 'arguments': {'city': 'Paris'}}], 'tools': TOOLS},
        {'tool_calls': [{'name': 'get_time', 'arguments': '{}'}], 'expect_call': False, 'tools': TOOLS},
        {'tool_calls': 'not json', 'expected_calls': [], 'expect_call': True}]}).get_json()
    assert [(r['ok'], r['category']) for r in out['results']] == [
        (True, None), (False, 'unexpected_call'), (False, 'invalid_arguments')]
    assert out['summary']['categories'] == {'unexpected_call': 1, 'invalid_arguments': 1}


@pytest.mark.parametrize('body,path', [
    ({'kind': 'json', 'rows': []}, 'rows'),
    ({'kind': 'xml', 'rows': [{}]}, 'kind'),
    ({'kind': 'json', 'structured': {'schema_source': 'custom'}, 'rows': [{}]}, 'structured'),
    ({'kind': 'tool_call', 'tool_call': {'order': 'sometimes'}, 'rows': [{}]}, 'tool_call.order'),
])
def test_try_out_validation(api, body, path):
    resp = api.post('/structured/test', body)
    assert resp.status_code == 400 and error_of(resp)['code'] == 'studio.invalid_request'
    assert any((d['path'] or '').startswith(path) for d in error_of(resp)['details']), error_of(resp)['details']


def test_write_routes_need_the_client_header(api):
    assert error_of(api.post('/structured/test', {}, headers={}))['code'] == 'studio.client_header_required'
    assert api.get('/structured/test').status_code == 405


# ------------------------------------------------------------------ probe


def test_probe_supported_engine(api, engine):
    out = api.post('/structured/probe', {'model': PLATFORM, 'checks': ['json_schema', 'tools']}).get_json()
    assert out['model'] == PLATFORM
    assert out['json_schema']['supported'] is True and out['json_schema']['reason'] == 'ok'
    assert out['tools']['supported'] is True and out['tools']['reason'] == 'ok'
    assert json.loads(out['tools']['sample'])['name'] == 'get_weather'
    sent = [r['body'] for r in engine.requests]
    assert sent[0]['response_format']['type'] == 'json_schema' and sent[0]['chat_template_kwargs'] == {
        'enable_thinking': False}
    assert sent[1]['tool_choice'] == 'auto' and sent[1]['tools'][0]['function']['name'] == 'get_weather'


def test_probe_engine_without_features(api, engine):
    engine.json_mode, engine.tools_mode = 'reject', 'not_enabled'
    out = api.post('/structured/probe', {'model': PLATFORM, 'checks': ['json_schema', 'tools'],
                                         'disable_thinking': False}).get_json()
    assert out['json_schema'] == {'supported': False, 'reason': 'rejected', 'status': 400,
                                  'latency_ms': out['json_schema']['latency_ms'], 'message': RF_ERROR, 'sample': None,
                                  'hint': 'The run will ask for JSON in the prompt and parse leniently'}
    tools = out['tools']
    assert (tools['supported'], tools['reason'], tools['status'], tools['message']) == (
        False, 'not_enabled', 400, AUTO_TOOL_ERROR)
    assert '--enable-auto-tool-choice' in tools['hint']
    assert 'chat_template_kwargs' not in engine.requests[0]['body']


def test_probe_parser_missing_ignored_format_and_required_choice(api, engine):
    engine.json_mode, engine.tools_mode = 'ignore', 'text'
    out = api.post('/structured/probe', {'model': PLATFORM, 'checks': ['json_schema', 'tools']}).get_json()
    assert out['json_schema']['supported'] is False and out['json_schema']['reason'] == 'not_json'
    assert out['tools']['supported'] is False and out['tools']['reason'] == 'parser_missing'
    engine.tools_mode = 'not_enabled'  # "required" does not need the auto parser flag
    out = api.post('/structured/probe', {'model': PLATFORM, 'checks': ['tools'], 'tool_choice': 'required'}).get_json()
    assert out['json_schema'] is None and out['tools']['supported'] is True


def test_probe_unreachable_and_unknown_endpoint(api, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    out = api.post('/structured/probe', {'model': PLATFORM, 'checks': ['tools']}).get_json()
    assert out['tools']['supported'] is None and out['tools']['reason'] == 'endpoint.unreachable'
    resp = api.post('/structured/probe', {'model': {'source': 'endpoint', 'endpoint_id': 'ep_nope', 'model': 'm'},
                                          'checks': ['tools']})
    assert resp.status_code == 400 and error_of(resp)['code'] == 'spec.unknown_ref'


# ------------------------------------------------------------------ tool-call benchmarks


def test_tool_call_benchmark_upload_suggestion_preview_and_create(api):
    up = api.upload([('tools.jsonl', TOOL_JSONL)]).get_json()
    assert up['suggested'] == {'kind': 'tool_call', 'mapping': {
        'tools': {'field': 'tools'}, 'tool_calls': {'field': 'tool_calls'}, 'should_call': {'field': 'should_call'},
        'id': {'field': 'id'}, 'input': {'field': 'question'}}}
    prev = api.post('/benchmarks/preview', {'upload_id': up['upload_id'], 'kind': 'tool_call',
                                            'mapping': TOOL_MAPPING, 'limit': 10}).get_json()
    assert prev['error_count'] == 0 and prev['total_rows'] == 6
    first = prev['rows'][0]
    assert first['record'] == {'id': 't1', 'subset': 'default', 'input': 'What is the weather in Paris?',
                               'target': '[{"name": "get_weather", "arguments": {"city": "Paris"}}]', 'choices': None,
                               'tools': TOOLS, 'expected_calls': [{'name': 'get_weather',
                                                                   'arguments': {'city': 'Paris'}}],
                               'expect_call': True}
    assert first['rendered_messages'] == [{'role': 'user', 'content': 'What is the weather in Paris?'}]
    assert prev['rows'][2]['record']['expect_call'] is False and prev['rows'][3]['record']['target'] == ''
    bench = create_benchmark(api, 'calls', 'tool_call', [('tools.jsonl', TOOL_JSONL)], TOOL_MAPPING,
                             scoring={'extractor_id': None, 'metrics': [], 'scorer': None, 'judge_template_id': None,
                                      'tool_call': {'tool_choice': 'auto', 'ignore_fields': ['unit']}})
    assert bench['kind'] == 'tool_call' and bench['materialized']['ok'] is True
    assert bench['scoring']['tool_call']['ignore_fields'] == ['unit'] and 'structured' not in bench['scoring']
    rows = api.get('/benchmarks/calls/rows').get_json()
    assert rows['total'] == 6 and rows['items'][5]['record']['expected_calls'][1]['arguments'] == {'city': 'Rome'}


def test_catalog_entry_for_tool_calls(api):
    from evalscope_studio.benchmarks import store
    create_benchmark(api, 'calls', 'tool_call', [('tools.jsonl', TOOL_JSONL)], TOOL_MAPPING)
    entry = next(e for e in store.catalog_entries() if e['ref'] == 'custom:calls')
    assert entry['tags'] == ['Custom', 'FunctionCalling'] and entry['metrics'] == ['accuracy']
    assert entry['requires'] == []


def test_tool_call_row_errors(api):
    rows = [{'id': 'a', 'question': 'q', 'tools': 'not json', 'tool_calls': []},
            {'id': 'b', 'question': 'q', 'tools': TOOLS, 'tool_calls': [{'name': 'send_mail', 'arguments': {}}]},
            {'id': 'c', 'question': 'q', 'tools': TOOLS, 'tool_calls': [{'name': 'get_time', 'arguments': {}}],
             'should_call': 'no'},
            {'id': 'd', 'question': 'q', 'tools': TOOLS, 'tool_calls': [], 'should_call': 'maybe'},
            {'id': 'e', 'question': 'q', 'tools': [{'type': 'function', 'function': {
                'name': 'f', 'parameters': {'type': 'object', 'properties': {'x': {'type': 'strange'}}}}}],
             'tool_calls': []}]
    data = ('\n'.join(json.dumps(r) for r in rows) + '\n').encode()
    up = api.upload([('bad.jsonl', data)]).get_json()['upload_id']
    prev = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'tool_call', 'mapping': TOOL_MAPPING,
                                            'limit': 10}).get_json()
    messages = [e['message'] for e in prev['errors']]
    assert messages[0].startswith('column "tools": tools are not JSON')
    assert messages[1] == 'expected call send_mail is not one of the tools'
    assert messages[2] == 'column "should_call" says no call but tool_calls are given'
    assert messages[3] == "column \"should_call\" is not a yes/no value: 'maybe'"
    assert messages[4].startswith('column "tools": tool f is not usable')


def test_tool_call_mapping_and_scoring_problems(api):
    up = api.upload([('tools.jsonl', TOOL_JSONL)]).get_json()['upload_id']
    resp = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'tool_call', 'mapping': {
        'input': {'field': 'question'}, 'reference': {'field': 'id'}}})
    assert error_of(resp)['code'] == 'benchmark.mapping_invalid'
    assert [d['path'] for d in error_of(resp)['details']] == ['mapping.tools', 'mapping.tool_calls',
                                                              'mapping.reference']
    resp = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'qa', 'mapping': {
        'input': {'field': 'question'}, 'tools': {'field': 'tools'}}})
    assert [d['path'] for d in error_of(resp)['details']] == ['mapping.tools']
    body = {'name': 'calls2', 'kind': 'tool_call', 'upload_id': up, 'mapping': TOOL_MAPPING,
            'scoring': {'metrics': ['accuracy'], 'structured': {'enabled': True}}}
    resp = api.post('/benchmarks', body)
    assert resp.status_code == 400
    assert [d['path'] for d in error_of(resp)['details']] == ['scoring.structured', 'scoring.metrics']


def test_structured_scoring_on_custom_benchmarks(api):
    scorer = {'name': 'sc', 'report_metric': 'accuracy', 'code': 'def score(s, p, e, r):\n    return 1\n'}
    assert api.post('/scorers', scorer).status_code == 201
    up = api.upload([('quiz.csv', QUIZ_CSV)]).get_json()['upload_id']
    resp = api.post('/benchmarks', {'name': 'q2', 'kind': 'mcq', 'upload_id': up, 'mapping': QUIZ_MAPPING,
                                    'scoring': {'scorer': 'sc', 'tool_call': {},
                                                'structured': {'scorer': {'type': 'json_valid'}}}})
    assert [d['path'] for d in error_of(resp)['details']] == ['scoring.tool_call', 'scoring.structured.scorer']
    bench = create_benchmark(api, 'quizj', 'mcq', [('quiz.csv', QUIZ_CSV)], QUIZ_MAPPING, scoring={
        'structured': {'mode': 'json_schema', 'scorer': None}})
    assert bench['scoring']['structured'] == {'enabled': True, 'mode': 'json_schema', 'schema_source': 'auto',
                                              'json_schema': None, 'answer_path': 'answer', 'fallback': True,
                                              'scorer': None}
    from evalscope_studio.benchmarks import store
    entry = next(e for e in store.catalog_entries() if e['ref'] == 'custom:quizj')
    assert entry['tags'] == ['Custom', 'MCQ', 'Structured'] and entry['metrics'] == ['accuracy']


# ------------------------------------------------------------------ compile hooks


def test_compile_hook_checks_per_benchmark_settings(api):
    from evalscope_studio.plugins.compile_hooks import benchmark_entry
    create_benchmark(api, 'calls', 'tool_call', [('tools.jsonl', TOOL_JSONL)], TOOL_MAPPING)
    ok = benchmark_entry('builtin:arc', {}, {'structured': {'mode': 'json_prompt'}}, 'benchmarks[0]')
    assert ok['errors'] == []
    bad = benchmark_entry('builtin:gsm8k', {}, {'structured': {}}, 'benchmarks[0]')
    assert [(e['code'], e['path']) for e in bad['errors']] == [
        ('spec.structured_unsupported', 'scoring.per_benchmark.builtin:gsm8k.structured')]
    bad = benchmark_entry('custom:calls', {}, {'structured': {}, 'tool_call': {'order': 'x'}}, 'benchmarks[1]')
    assert [e['code'] for e in bad['errors']] == ['spec.structured_unsupported', 'spec.task_config_invalid']
    bad = benchmark_entry('builtin:arc', {}, {'tool_call': {}, 'structured': {'schema_source': 'custom'}}, 'b')
    assert [e['code'] for e in bad['errors']] == ['spec.task_config_invalid', 'spec.tool_call_unsupported']
    assert benchmark_entry('custom:calls', {}, {'tool_call': {'tool_choice': 'required'}}, 'b')['errors'] == []


def test_preflight_blocks_engines_without_tool_calls(api, engine):
    from evalscope_studio import _compat as core
    from evalscope_studio.plugins import tool_call
    create_benchmark(api, 'calls', 'tool_call', [('tools.jsonl', TOOL_JSONL)], TOOL_MAPPING)
    spec = {'model': PLATFORM, 'benchmarks': [{'ref': 'custom:calls'}, {'ref': 'builtin:general_fc'},
                                              {'ref': 'builtin:arc'}], 'params': {}}
    assert tool_call.tool_benchmarks(spec) == [('custom:calls', 'auto'), ('builtin:general_fc', 'auto')]
    tool_call.preflight(spec)  # supported: nothing raised
    engine.tools_mode = 'not_enabled'
    with pytest.raises(core.StudioError) as info:
        tool_call.preflight(spec)
    err = info.value
    assert (err.status, err.code) == (400, 'task.tools_unsupported')
    assert err.params['reason'] == 'not_enabled' and err.params['refs'] == ['custom:calls', 'builtin:general_fc']
    assert err.params['detail'] == AUTO_TOOL_ERROR and '--tool-call-parser' in err.params['hint']
    spec['scoring'] = {'per_benchmark': {'custom:calls': {'tool_call': {'tool_choice': 'none'}}}}
    spec['benchmarks'] = spec['benchmarks'][:1]
    tool_call.preflight(spec)  # tool_choice none needs no tool support
    tool_call.preflight({'model': PLATFORM, 'benchmarks': [{'ref': 'builtin:arc'}]})
