"""Per-sample score values of code benchmarks (HumanEval writes ``acc`` as a boolean)."""

from evalscope_studio.results import samples


def _row(value, metadata=None):
    # The shape get_model_prediction returns for one HumanEval review (gpu3, 2026-10-22).
    return {
        'Index': 1, 'Metadata': {'task_id': 'HumanEval/1'}, 'Messages': [{'role': 'user', 'content': 'q'},
                                                                         {'role': 'assistant', 'content': 'a'}],
        'Generated': 'a', 'Gold': '*No Gold Provided*', 'NScore': float(bool(value.get('acc'))), 'Status': 'success',
        'Score': {'value': value, 'main_score_name': 'acc', 'extracted_prediction': 'def f(): pass',
                  'metadata': metadata or {}},
    }


def test_boolean_scores_become_numbers():
    passed = samples._item('builtin:humaneval', 'openai_humaneval', _row({'acc': True}))
    failed = samples._item('builtin:humaneval', 'openai_humaneval', _row({'acc': False}))
    assert passed['score']['main_value'] == 1.0 and type(passed['score']['main_value']) is float
    assert failed['score']['main_value'] == 0.0 and type(failed['score']['main_value']) is float
    assert failed['score']['values'] == {'acc': 0.0}
    mixed = samples._item('builtin:x', 's', _row({'acc': 0.5, 'pass': True, 'n': None}))
    assert mixed['score']['values'] == {'acc': 0.5, 'pass': 1.0, 'n': None}


def test_execution_result_is_kept_in_metadata():
    ex = {'status': 'error', 'tool_name': 'python_executor', 'output': '', 'metadata': {},
          'error': 'Traceback (most recent call last):\nAssertionError\n'}
    item = samples._item('builtin:humaneval', 'openai_humaneval',
                         _row({'acc': False}, {'task_id': 'HumanEval/1', 'timeout': 4, 'execution_result': ex}))
    assert item['score']['metadata']['execution_result'] == ex
    assert item['score']['metadata']['timeout'] == 4
