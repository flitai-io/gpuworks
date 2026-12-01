"""Scorer dry runs in the child process: timeout, exceptions, memory limit, environment, output."""

import pytest

from evalscope_studio.scoring.sandbox import dry_run
from evalscope_studio.scoring.sandbox_child import normalize_result

ROW = {'sample': {'n': 1}, 'prediction': 'p', 'extracted': 'e', 'reference': 'r'}


def code(body: str) -> str:
    return 'def score(sample, prediction, extracted, reference):\n' + ''.join(
        '    ' + line + '\n' for line in body.splitlines())


def test_arguments_reach_the_function_and_return_shapes():
    res = dry_run(code('return {"score": True, "reason": repr((sample, prediction, extracted, reference)), '
                       '"extra": {"recall": 0.5}}'), [ROW, {'prediction': 'only'}], 10)
    assert res['ok'] and res['results'][0]['value'] == 1.0 and res['results'][0]['extra'] == {'recall': 0.5}
    assert res['results'][0]['reason'] == "({'n': 1}, 'p', 'e', 'r')"
    assert res['results'][1]['reason'] == "({}, 'only', 'only', None)"


@pytest.mark.parametrize('value, expected', [(True, 1.0), (0, 0.0), (0.25, 0.25),
                                             ({'score': 1, 'extra': {'f1': True}}, 1.0)])
def test_normalize_accepts(value, expected):
    assert normalize_result(value)['value'] == expected


@pytest.mark.parametrize('value', ['1', None, [1], {'reason': 'x'}, float('nan'), {'score': 1, 'extra': [1]},
                                   {'score': 1, 'extra': {'a': 'x'}}])
def test_normalize_rejects(value):
    with pytest.raises(TypeError):
        normalize_result(value)


def test_wrong_return_type_is_a_row_error():
    res = dry_run(code('return "yes"'), [ROW], 10)
    err = res['results'][0]['error']
    assert res['ok'] and err['type'] == 'TypeError' and 'it must return a number, a bool or' in err['message']


def test_load_errors():
    res = dry_run('def score(a, b, c, d):\n    return (\n', [ROW], 10)
    assert res['ok'] is False and res['results'] == [] and res['load_error']['type'] == 'SyntaxError'
    assert res['load_error']['line'] == 2
    res = dry_run('import no_such_module_studio\n' + code('return 1'), [ROW], 10)
    assert res['load_error']['type'] == 'ModuleNotFoundError' and res['load_error']['line'] == 1
    res = dry_run('x = 1\n', [ROW], 10)
    assert res['load_error']['type'] == 'TypeError'


def test_timeout_keeps_finished_rows():
    res = dry_run(code('if sample.get("slow"):\n    while True: pass\nreturn 1'),
                  [ROW, ROW, {'sample': {'slow': 1}}, ROW], 3)
    assert res['timed_out'] is True and res['ok'] is False
    assert [r['index'] for r in res['results']] == [0, 1] and all(r['ok'] for r in res['results'])
    assert res['summary'] == {'rows': 4, 'ok': 2, 'failed': 0, 'mean': 1.0}


def test_timeout_while_loading():
    res = dry_run('import time\ntime.sleep(30)\n' + code('return 1'), [ROW], 2)
    assert res['timed_out'] and res['load_error']['type'] == 'TimeoutError'


def test_memory_limit():
    res = dry_run(code('blob = bytearray(3 * 1024 ** 3)\nreturn 1'), [ROW, ROW], 20)
    assert [r['error']['type'] for r in res['results']] == ['MemoryError', 'MemoryError']
    small = dry_run(code('blob = bytearray(50 * 1024 ** 2)\nreturn len(blob) > 0'), [ROW], 20)
    assert small['results'][0]['value'] == 1.0


def test_environment_is_scrubbed(monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_KEY', 'sk-platform')
    monkeypatch.setenv('OPENAI_API_KEY', 'sk-openai')
    monkeypatch.setenv('HF_TOKEN', 'hf-secret')
    monkeypatch.setenv('SOME_SECRET', 'x')
    monkeypatch.setenv('TZ', 'Asia/Shanghai')
    res = dry_run('import os\n' + code('return {"score": 1, "reason": ",".join(sorted(os.environ))}'), [ROW], 10)
    names = res['results'][0]['reason'].split(',')
    assert 'TZ' in names and not any(n.endswith(('_KEY', '_TOKEN', '_SECRET')) for n in names)
    cwd = dry_run('import os\n' + code('return {"score": 1, "reason": os.getcwd()}'), [ROW], 10)
    assert '/studio-scorer-' in cwd['results'][0]['reason']


def test_stdout_is_captured_and_capped():
    res = dry_run('print("loading")\n' + code('print("row", sample.get("n"))\nreturn 1'), [ROW, ROW], 10)
    assert res['stdout'] == 'loading\nrow 1\nrow 1\n'
    big = dry_run(code('print("x" * 100000)\nreturn 1'), [ROW], 10)
    assert len(big['stdout']) == 16 * 1024


def test_process_crash_is_reported():
    res = dry_run('import os\n' + code('os._exit(3)'), [ROW, ROW], 10)
    assert res['ok'] is False and res['results'][0]['error']['type'] == 'ProcessExit'
    assert 'exited with code 3' in res['results'][0]['error']['message']


def test_traceback_truncated():
    res = dry_run(code('raise ValueError("x" * 20000)'), [ROW], 10)
    assert len(res['results'][0]['error']['traceback']) <= 8 * 1024 + 20
