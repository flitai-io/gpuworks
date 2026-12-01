"""Every metric of a report carries its score formatted by its own semantics (api.md §11.1)."""
from evalscope_studio.results.reports import _metric_entry


def _metric(name, score, semantics):
    return {'identity': {'name': name, 'aggregation': 'mean', 'dimensions': {}}, 'score': score, 'num': 20,
            'semantics': semantics, 'categories': []}


# The semantics EvalScope 1.14 writes for general_fc (gpu3 report of 2026-10-22).
RATE = {'kind': 'quality', 'display_kind': 'percent', 'display_unit': '%', 'display_precision': 1,
        'display_multiplier': 100.0}
COUNT = {'kind': 'diagnostic', 'display_kind': 'number', 'display_unit': None, 'display_precision': 0,
         'display_multiplier': None}


def test_rates_show_as_percent_and_counts_as_numbers():
    assert _metric_entry(_metric('tool_call_f1', 0.4444, RATE))['display'] == '44.4%'
    entry = _metric_entry(_metric('count_finish_reason_tool_call', 3.0, COUNT))
    assert entry['display'] == '3'
    assert entry['kind'] == 'diagnostic'


def test_missing_score_or_semantics():
    assert _metric_entry(_metric('x', None, RATE))['display'] is None
    assert _metric_entry(_metric('x', 0.25, None))['display'] == '0.2'
