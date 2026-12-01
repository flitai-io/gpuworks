"""POST /compile and /validate-yaml: literal TaskConfig output for the default combinations the UI sends."""

import pytest
import yaml

from helpers import error_of, post

QWEN = {'source': 'platform', 'model': 'Qwen/Qwen3-0.6B-3a8f'}


def compile_(client, spec):
    r = post(client, '/api/v1/studio/compile', {'spec': spec})
    assert r.status_code == 200, r.get_data(as_text=True)
    return r.get_json()


def test_wizard_defaults_quick_checkup(lstudio, monkeypatch):
    """What the wizard sends: model + suite benchmarks + limit, everything else defaulted.

    (IFEval is not used here: the r3 image lacks its ``langdetect`` dependency, which compile reports.)
    """
    client, _ = lstudio
    monkeypatch.setenv('EVALSCOPE_DEFAULT_TIMEOUT', '1800')
    monkeypatch.setenv('EVALSCOPE_DEFAULT_MAX_TOKENS', '8192')
    spec = {'name': 'Qwen3-0.6B 快速体检', 'model': QWEN, 'suite_id': 'builtin:quick-checkup',
            'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main']}},
                           {'ref': 'builtin:arc', 'args': {'subset_list': ['ARC-Challenge']}},
                           {'ref': 'builtin:ceval', 'args': {'subset_list': ['law']}}],
            'params': {'limit': 50}}
    body = compile_(client, spec)
    assert body['ok'] is True and body['errors'] == [] and body['warnings'] == []
    assert body['task_config'] == {
        'model': 'Qwen/Qwen3-0.6B-3a8f', 'eval_type': 'openai_api', 'datasets': ['gsm8k', 'arc', 'ceval'],
        'dataset_args': {'gsm8k': {'subset_list': ['main']}, 'arc': {'subset_list': ['ARC-Challenge']},
                         'ceval': {'subset_list': ['law']}},
        'limit': 50, 'eval_batch_size': 8, 'repeats': 1, 'seed': 42,
        'generation_config': {'max_tokens': 8192, 'timeout': 1800.0,
                              'extra_body': {'chat_template_kwargs': {'enable_thinking': False}}},
        'ignore_errors': False, 'analysis_report': False,
    }
    assert body['plugins'] == {'benchmarks': [], 'scorers': []}
    assert body['estimate'] == {'samples': 124, 'model_requests': 124, 'judge_requests': 0, 'per_benchmark': [
        {'ref': 'builtin:gsm8k', 'samples': 50}, {'ref': 'builtin:arc', 'samples': 50},
        {'ref': 'builtin:ceval', 'samples': 24}]}  # ceval law has 24 items
    text = body['task_config_yaml']
    assert text.startswith('# managed by studio: api_url, api_key, work_dir')
    assert yaml.safe_load(text) == body['task_config']
    assert 'api_key' not in body['task_config'] and 'work_dir' not in body['task_config']


def test_explicit_params_thinking_on_and_generation_extra(lstudio):
    client, _ = lstudio
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'few_shot_num': 0}}],
            'params': {'limit': None, 'eval_batch_size': 4, 'timeout': 60, 'repeats': 2, 'seed': None, 'max_tokens': 256,
                       'temperature': 0.6, 'top_p': 0.95, 'disable_thinking': False,
                       'generation_extra': {'top_k': 20, 'extra_body': {'repetition_penalty': 1.05}},
                       'ignore_errors': True, 'analysis_report': True}}
    tc = compile_(client, spec)['task_config']
    assert tc == {
        'model': 'Qwen/Qwen3-0.6B-3a8f', 'eval_type': 'openai_api', 'datasets': ['gsm8k'],
        'dataset_args': {'gsm8k': {'few_shot_num': 0}}, 'eval_batch_size': 4, 'repeats': 2,
        'generation_config': {'max_tokens': 256, 'timeout': 60.0, 'temperature': 0.6, 'top_p': 0.95, 'top_k': 20,
                              'extra_body': {'repetition_penalty': 1.05}},
        'ignore_errors': True, 'analysis_report': True,
    }


def test_estimate_counts_subsets_and_repeats(lstudio):
    client, _ = lstudio
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:math_500', 'args': {}},
                                                           {'ref': 'builtin:aime25', 'args': {}}],
                             'params': {'limit': 100, 'repeats': 2}})
    # MATH-500 levels 43/90/105/128/134 capped at 100 -> 433; AIME25 30
    assert body['estimate']['per_benchmark'] == [{'ref': 'builtin:math_500', 'samples': 433},
                                                 {'ref': 'builtin:aime25', 'samples': 30}]
    assert body['estimate']['samples'] == 463 and body['estimate']['model_requests'] == 926


def test_custom_benchmark_with_extractor_scorer_and_judge(lstudio, fake_lib):
    client, _ = lstudio
    fake_lib.add_benchmark('faq', {'geo': 2, 'math': 1})
    fake_lib.add_scorer('exact_or_contains', 'accuracy')
    ep = post(client, '/api/v1/studio/endpoints', {'name': 'j', 'base_url': 'https://judge.example/v1',
                                                  'key_mode': 'none'}).get_json()
    judge_ref = {'source': 'endpoint', 'endpoint_id': ep['id'], 'model': 'gpt-4o-mini'}
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'subset_list': ['main'], 'few_shot_num': 0}},
                                          {'ref': 'custom:faq', 'args': {}}],
            'params': {'limit': 50},
            'scoring': {'judge': {'template_id': 'builtin:strict-correctness', 'model': judge_ref, 'strategy': 'auto'},
                        'per_benchmark': {'custom:faq': {'extractor_id': 'builtin:last-line', 'metrics': ['accuracy'],
                                                         'scorer': 'exact_or_contains'}}}}
    body = compile_(client, spec)
    assert body['ok'] is True, body['errors']
    tc = body['task_config']
    assert tc['datasets'] == ['gsm8k', 'studio_faq']
    assert tc['dataset_args']['studio_faq'] == {
        'filters': {'remove_until': {'delimiter': '</think>'}, 'regex': {'regex_pattern': r'([^\n]+)\s*$', 'group_select': -1}},
        'metric_list': ['accuracy']}
    assert list(tc['dataset_args']['studio_faq']['filters']) == ['remove_until', 'regex']  # order kept
    assert tc['judge'] == {
        'strategy': 'auto', 'models': [{'model_id': 'gpt-4o-mini', 'generation_config': {'temperature': 0, 'max_tokens': 1024}}],
        'contract': {'prompt_template': 'Q: {question}\nGold: {gold}\nAnswer: {pred}\nScale:\n- A: correct\n- B: wrong',
                     'score_type': 'pattern', 'score_mapping': {'A': 1.0, 'B': 0.0}},
        'repeats': 1, 'aggregation': 'mean'}
    assert body['plugins'] == {'benchmarks': ['faq'], 'scorers': ['exact_or_contains']}
    assert body['warnings'] == [{'code': 'spec.judge_not_customizable',
                                 'message': 'gsm8k uses its own judge prompt; the template does not apply to it',
                                 'params': {'ref': 'builtin:gsm8k'}}]
    assert body['estimate'] == {'samples': 53, 'model_requests': 53, 'judge_requests': 3, 'per_benchmark': [
        {'ref': 'builtin:gsm8k', 'samples': 50}, {'ref': 'custom:faq', 'samples': 3}]}


def test_scorer_on_builtin_benchmark_is_an_extra_metric(lstudio, fake_lib):
    client, ctx = lstudio
    fake_lib.add_scorer('kw', 'accuracy')
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}],
                             'scoring': {'per_benchmark': {'builtin:gsm8k': {'scorer': 'kw'}}}})
    assert body['ok'] is True
    assert body['task_config']['dataset_args']['gsm8k']['metric_list'] == [{'accuracy': {'numeric': True}},
                                                                          'studio_scorer_kw']
    assert [w['code'] for w in body['warnings']] == ['spec.scorer_diagnostic']
    assert body['plugins'] == {'benchmarks': [], 'scorers': ['kw']}


def test_custom_default_scorer_joins_metric_override(lstudio, fake_lib):
    client, ctx = lstudio
    fake_lib.add_benchmark('faq', {'default': 3}, scoring={'scorer': 'partial'})
    fake_lib.add_scorer('partial', 'normalized_score')
    from evalscope_studio.runner.compile import compile_spec

    compiled = compile_spec(ctx, {'model': QWEN, 'benchmarks': [{'ref': 'custom:faq', 'args': {}}],
                                  'scoring': {'per_benchmark': {'custom:faq': {'metrics': ['BLEU']}}}})
    assert compiled.ok
    assert compiled.task_config['dataset_args']['studio_faq'] == {'metric_list': ['BLEU', 'normalized_score']}
    assert compiled.plugins == {'benchmarks': ['faq'], 'scorers': ['partial']}


@pytest.mark.parametrize('spec_patch,code,path', [
    ({'benchmarks': [{'ref': 'builtin:nope_bench', 'args': {}}]}, 'spec.unknown_benchmark', 'benchmarks[0].ref'),
    ({'benchmarks': [{'ref': 'custom:missing', 'args': {}}]}, 'spec.unknown_benchmark', 'benchmarks[0]'),
    ({'benchmarks': [{'ref': 'custom:broken', 'args': {}}]}, 'spec.custom_benchmark_invalid', 'benchmarks[0]'),
    ({'model': None}, 'spec.task_config_invalid', 'model'),
    ({'benchmarks': []}, 'spec.task_config_invalid', 'benchmarks'),
    ({'model': {'source': 'endpoint', 'endpoint_id': 'ep_aaaaaaaaaa', 'model': 'x'}}, 'spec.unknown_ref', 'model'),
    ({'scoring': {'per_benchmark': {'builtin:gsm8k': {'extractor_id': 'ex_missingone'}}}}, 'spec.unknown_ref',
     'benchmarks[0]'),
    ({'scoring': {'per_benchmark': {'builtin:arc': {'scorer': None}}}}, 'spec.unknown_ref', 'scoring.per_benchmark.builtin:arc'),
    ({'scoring': {'per_benchmark': {'builtin:gsm8k': {'scorer': 'ghost'}}}}, 'spec.unknown_ref', 'benchmarks[0]'),
    ({'scoring': {'judge': {'template_id': 'jt_aaaaaaaaaa'}}}, 'spec.unknown_ref', 'scoring.judge.template_id'),
    ({'scoring': {'judge': {'template_id': 'builtin:strict-correctness'}}}, 'spec.judge_required',
     'scoring.judge.model'),
    ({'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'filters': {'remove_whitespace': {}}}}],
      'scoring': {'per_benchmark': {'builtin:gsm8k': {'extractor_id': 'builtin:last-line'}}}}, 'spec.conflicting_fields',
     'benchmarks[0]'),
    ({'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'metric_list': ['acc']}}],
      'scoring': {'per_benchmark': {'builtin:gsm8k': {'metrics': ['accuracy']}}}}, 'spec.conflicting_fields',
     'benchmarks[0]'),
    ({'task_config_overrides': {'api_key': 'sk-x'}}, 'spec.managed_field', 'task_config_overrides.api_key'),
    ({'task_config_overrides': {'judge': {'models': [{'model_id': 'x', 'api_url': 'http://x'}]}}}, 'spec.managed_field',
     'task_config_overrides.judge.models[0].api_url'),
    ({'task_config_overrides': {'eval_batch_size': 'many'}}, 'spec.task_config_invalid', 'task_config.eval_batch_size'),
    ({'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'extra_params': {'no_such_param': 1}}}]}, 'spec.task_config_invalid',
     'task_config.dataset_args.gsm8k'),
    # the benchmark's own judge template is used, but it recommends no judge model
    ({'benchmarks': [{'ref': 'custom:needs_judge', 'args': {}}]}, 'spec.judge_required', 'scoring.judge.model'),
    ({'benchmarks': [{'ref': 'builtin:humaneval', 'args': {}}]}, 'spec.sandbox_unavailable', 'sandbox'),
])
def test_compile_errors(lstudio, fake_lib, spec_patch, code, path):
    client, _ = lstudio
    fake_lib.add_benchmark('broken', {'default': 1}, ok=False)
    fake_lib.add_benchmark('needs_judge', {'default': 1}, scoring={'judge_template_id': 'builtin:strict-correctness'})
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}]}
    spec.update(spec_patch)
    body = compile_(client, spec)
    assert body['ok'] is False
    assert any(e['code'] == code and e['path'] == path for e in body['errors']), body['errors']
    assert isinstance(body['task_config'], dict)  # still the best effort


def test_platform_ref_without_platform_endpoint(make_studio, fake_lib):
    app, ctx = make_studio()
    ctx.provider = fake_lib
    body = compile_(app.test_client(), {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}]})
    assert body['errors'][0]['code'] == 'spec.unknown_ref' and body['errors'][0]['params']['kind'] == 'platform'


@pytest.mark.parametrize('bad', [
    {'spec': {'model': QWEN, 'benchmarks': [{'ref': 'gsm8k'}]}},
    {'spec': {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {'local_path': '/etc'}}]}},
    {'spec': {'model': {'source': 'cloud', 'model': 'x'}}},
    {'spec': {'params': {'limit': 0}}},
    {'spec': {'scoring': {'judge': {'template_id': 'x', 'strategy': 'always'}}}},
    {},
])
def test_malformed_body_is_400(lstudio, bad):
    client, _ = lstudio
    r = post(client, '/api/v1/studio/compile', bad)
    assert r.status_code == 400
    err = error_of(r)
    assert err['code'] == 'studio.invalid_request' and err['details'] and err['details'][0]['path'].startswith('spec')


def test_offline_mode_reports_missing_datasets(lstudio, monkeypatch, tmp_path):
    client, _ = lstudio
    monkeypatch.setenv('EVALSCOPE_DATASETS_OFFLINE', '1')
    monkeypatch.setenv('MODELSCOPE_CACHE', str(tmp_path / 'empty-cache'))
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}]})
    err = next(e for e in body['errors'] if e['code'] == 'spec.dataset_offline')
    assert err['params']['missing'] == [{'benchmark': 'gsm8k', 'dataset_id': 'AI-ModelScope/gsm8k',
                                         'command': 'modelscope download --dataset AI-ModelScope/gsm8k --cache_dir ./cache'}]


def test_sandbox_benchmark_enabled_when_docker_answers(lstudio, monkeypatch):
    client, _ = lstudio
    from evalscope_studio import platform

    monkeypatch.setattr(platform, 'sandbox_status', lambda: (True, None))
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:humaneval', 'args': {}}]})
    # The pool is the batch size (8 by default) capped at EVALSCOPE_STUDIO_SANDBOX_POOL (4).
    assert body['task_config']['sandbox'] == {'enabled': True, 'pool_size': 4}
    assert body['warnings'][0]['code'] == 'spec.sandbox_enabled'
    assert not any(e['code'] == 'spec.sandbox_unavailable' for e in body['errors'])
    # Anything left is TaskConfig refusing the sandbox itself (the r3 image lacks ms_enclave): reported, not hidden.
    assert all(e['code'] == 'spec.task_config_invalid' and 'ms_enclave' in e['message'] for e in body['errors'])


def test_missing_benchmark_dependency_is_reported(lstudio):
    client, _ = lstudio
    try:
        import langdetect  # noqa: F401
        pytest.skip('this image ships langdetect')
    except ImportError:
        pass
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:ifeval', 'args': {}}]})
    assert body['ok'] is False
    assert body['errors'][0]['path'] == 'task_config.dataset_args.ifeval' and 'langdetect' in body['errors'][0]['message']


def test_overrides_merge_patch(lstudio):
    client, _ = lstudio
    body = compile_(client, {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}], 'params': {'limit': 5},
                             'task_config_overrides': {'limit': 20, 'seed': None,
                                                       'generation_config': {'extra_body': None, 'stream': True}}})
    tc = body['task_config']
    assert tc['limit'] == 20 and 'seed' not in tc
    assert tc['generation_config'] == {'stream': True}


def test_validate_yaml_round_trip(lstudio):
    client, _ = lstudio
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}], 'params': {'limit': 5}}
    compiled = compile_(client, spec)
    edited = yaml.safe_load(compiled['task_config_yaml'])
    edited['limit'] = 20
    del edited['seed']
    edited['generation_config']['top_k'] = 5
    r = post(client, '/api/v1/studio/validate-yaml', {'spec': spec, 'task_config_yaml': yaml.safe_dump(edited)})
    body = r.get_json()
    assert r.status_code == 200 and body['ok'] is True
    assert body['task_config_overrides'] == {'limit': 20, 'seed': None, 'generation_config': {'top_k': 5}}
    assert body['compile']['task_config'] == edited
    # the unchanged YAML gives no overrides at all
    r = post(client, '/api/v1/studio/validate-yaml', {'spec': spec, 'task_config_yaml': compiled['task_config_yaml']})
    assert r.get_json()['task_config_overrides'] == {}


def test_validate_yaml_syntax_and_managed_errors(lstudio):
    client, _ = lstudio
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:gsm8k', 'args': {}}]}
    r = post(client, '/api/v1/studio/validate-yaml', {'spec': spec, 'task_config_yaml': 'model: x\nlimit: [1,\n  seed: 2\n'})
    body = r.get_json()
    assert r.status_code == 200 and body['ok'] is False
    err = body['errors'][0]
    assert err['code'] == 'spec.yaml_syntax' and err['params']['line'] >= 2 and err['params']['column'] >= 1
    r = post(client, '/api/v1/studio/validate-yaml', {'spec': spec, 'task_config_yaml': 'model: x\napi_key: sk-1\n'})
    assert r.get_json()['errors'][0]['code'] == 'spec.managed_field'
    r = post(client, '/api/v1/studio/validate-yaml', {'spec': spec, 'task_config_yaml': '- a\n- b\n'})
    assert r.get_json()['errors'][0]['code'] == 'spec.yaml_syntax'


def test_merge_patch_and_make_patch_are_inverse():
    from evalscope_studio.runner.compile import make_patch, merge_patch

    base = {'a': 1, 'b': {'c': 2, 'd': [1, 2]}, 'e': 'x'}
    new = {'a': 1, 'b': {'c': 3, 'd': [1]}, 'f': {'g': None}}
    patch = make_patch(base, new)
    assert patch == {'b': {'c': 3, 'd': [1]}, 'e': None, 'f': {'g': None}}
    assert merge_patch(base, patch) == {'a': 1, 'b': {'c': 3, 'd': [1]}, 'f': {}}


def test_sandbox_pool_follows_batch_size_and_cap(lstudio, monkeypatch):
    client, _ = lstudio
    from evalscope_studio import platform

    monkeypatch.setattr(platform, 'sandbox_status', lambda: (True, None))
    spec = {'model': QWEN, 'benchmarks': [{'ref': 'builtin:humaneval', 'args': {}}], 'params': {'eval_batch_size': 2}}
    assert compile_(client, spec)['task_config']['sandbox']['pool_size'] == 2
    monkeypatch.setenv('EVALSCOPE_STUDIO_SANDBOX_POOL', '1')
    spec['params']['eval_batch_size'] = 16
    assert compile_(client, spec)['task_config']['sandbox']['pool_size'] == 1
    monkeypatch.setenv('EVALSCOPE_STUDIO_SANDBOX_POOL', 'junk')
    assert compile_(client, spec)['task_config']['sandbox']['pool_size'] == 4
    # An override still wins: it is the user's TaskConfig.
    spec['task_config_overrides'] = {'sandbox': {'pool_size': 6}}
    assert compile_(client, spec)['task_config']['sandbox']['pool_size'] == 6
