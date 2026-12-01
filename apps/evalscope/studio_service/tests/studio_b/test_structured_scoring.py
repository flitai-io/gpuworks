"""JSON parsing, JSON scorers and tool-call matching (api.md §13), without HTTP or EvalScope runs."""

import pytest

from evalscope_studio.scoring import structured as st
from evalscope_studio.scoring import tool_match as tm

# ------------------------------------------------------------------ lenient parsing


@pytest.mark.parametrize('text,value,how', [
    ('{"answer": "B"}', {'answer': 'B'}, 'direct'),
    ('  [1, 2]  ', [1, 2], 'direct'),
    ('<think>{"answer": "A"}</think>{"answer": "B"}', {'answer': 'B'}, 'direct'),
    ('reasoning...</think>\n{"answer": "C"}', {'answer': 'C'}, 'direct'),
    ('Sure:\n```json\n{"answer": "D"}\n```\nbye', {'answer': 'D'}, 'fenced'),
    ('The result is {"answer": "E", "n": {"x": 1}} and more {"answer": "F"}', {'answer': 'E', 'n': {'x': 1}},
     'embedded'),
    ('a {broken then {"ok": true}', {'ok': True}, 'embedded'),
])
def test_parse_lenient_finds_the_json(text, value, how):
    assert st.parse_lenient(text) == {'ok': True, 'value': value, 'error': None, 'how': how}


@pytest.mark.parametrize('text,error', [
    ('', 'empty output'),
    ('<think>only thinking</think>', 'empty output'),
    ('"just a string"', 'the output is a JSON str, not an object or array'),
])
def test_parse_lenient_failures(text, error):
    assert st.parse_lenient(text) == {'ok': False, 'value': None, 'error': error, 'how': None}


def test_parse_lenient_broken_json_reports_the_decoder_error():
    out = st.parse_lenient('Here: {"answer": "B"')
    assert out['ok'] is False and out['error'].startswith('Expecting value') and out['how'] is None


def test_paths():
    value = {'a': {'b': [{'c': 1}, {'c': 2}]}, 'x': 0}
    assert st.get_path(value, 'a.b[1].c') == (True, 2)
    assert st.get_path(value, '$.x') == (True, 0)
    assert st.get_path(value, '$') == (True, value)
    assert st.get_path(value, 'a.b[5].c') == (False, None)
    assert st.get_path(value, 'a.missing') == (False, None)
    assert st.format_path(['a', 'b', 1, 'c']) == 'a.b[1].c'


# ------------------------------------------------------------------ schemas and settings


def test_auto_schema_and_response_format():
    mcq = st.auto_schema('mcq', ['x', 'y', 'z'])
    assert mcq == {'type': 'object', 'properties': {'reasoning': {'type': 'string'},
                                                    'answer': {'type': 'string', 'enum': ['A', 'B', 'C']}},
                   'required': ['reasoning', 'answer'], 'additionalProperties': False}
    assert st.auto_schema('qa')['properties']['answer'] == {'type': 'string'}
    assert st.response_format(mcq) == {'type': 'json_schema', 'json_schema': {
        'name': 'studio_answer', 'schema': mcq, 'strict': True}}
    assert 'strict' not in st.response_format(mcq, strict=False)['json_schema']
    text = st.instruction(mcq, 'mcq', 'answer')
    assert text.startswith('Reply with a single JSON object and nothing else') and 'letter' in text


def test_settings_validation():
    assert st.StructuredOutput().model_dump() == {
        'enabled': True, 'mode': 'json_schema', 'schema_source': 'auto', 'json_schema': None, 'answer_path': 'answer',
        'fallback': True, 'scorer': None}
    with pytest.raises(ValueError, match='schema_source=custom needs json_schema'):
        st.StructuredOutput(schema_source='custom')
    with pytest.raises(ValueError, match='not a valid JSON Schema'):
        st.StructuredOutput(schema_source='custom', json_schema={'type': 'nope'})
    with pytest.raises(ValueError, match='at least one field check'):
        st.JsonScorer(type='fields')
    with pytest.raises(ValueError):
        st.StructuredOutput(mode='free')


# ------------------------------------------------------------------ JSON scorers

FIELDS = st.JsonScorer(type='fields', fields=[
    st.FieldCheck(path='city', compare='exact', normalize='trim_lower'),
    st.FieldCheck(path='temperature', compare='number', tolerance=0.5),
    st.FieldCheck(path='tags', compare='set'),
    st.FieldCheck(path='code', compare='regex', expected=r'^[A-Z]{3}$'),
])
CITY_SCHEMA = {'type': 'object', 'properties': {'city': {'type': 'string'}, 'temperature': {'type': 'number'}},
               'required': ['city', 'temperature']}


def test_fields_scorer_all_pass():
    settings = st.StructuredOutput(schema_source='custom', json_schema=CITY_SCHEMA, answer_path='city', scorer=FIELDS)
    out = st.evaluate(settings, 'qa', '{"city": " paris ", "temperature": 21.7, "tags": ["b", "a"], "code": "CDG"}',
                      '{"city": "Paris", "temperature": 21.5, "tags": ["a", "b"]}', mode='constrained')
    assert out['ok'] is True and out['value'] == 1.0 and out['partial'] == 1.0 and out['errors'] == []
    assert out['mode'] == 'constrained' and out['answer'] == ' paris ' and out['category'] is None


def test_fields_scorer_lists_each_problem():
    settings = st.StructuredOutput(schema_source='custom', json_schema=CITY_SCHEMA, answer_path='city', scorer=FIELDS)
    out = st.evaluate(settings, 'qa', '{"city": "Lyon", "temperature": 25, "tags": ["a", "c"], "code": "cdg"}',
                      {'city': 'Paris', 'temperature': 21.5, 'tags': ['a', 'b']})
    assert out['ok'] is False and out['value'] == 0.0 and out['partial'] == 0.0
    assert [(e['category'], e['path']) for e in out['errors']] == [
        ('field_mismatch', 'city'), ('field_mismatch', 'temperature'), ('field_mismatch', 'tags'),
        ('field_mismatch', 'code')]
    assert out['errors'][1]['message'] == '25 differs from 21.5 by more than 0.5'
    assert out['errors'][2]['message'] == "missing ['b']; unexpected ['c']"
    assert out['category'] == 'field_mismatch'


def test_fields_scorer_missing_field_and_partial_credit():
    scorer = st.JsonScorer(type='fields', fields=[st.FieldCheck(path='a'), st.FieldCheck(path='b.c')])
    out = st.evaluate(st.StructuredOutput(scorer=scorer), 'qa', '{"a": "x"}', '{"a": "x", "b": {"c": 1}}')
    assert out['partial'] == 0.5 and out['ok'] is False
    assert out['errors'] == [{'category': 'missing_field', 'path': 'b.c', 'message': 'not in the output',
                              'expected': 1, 'actual': None}]


def test_plain_text_reference_is_the_expected_value():
    scorer = st.JsonScorer(type='fields', fields=[st.FieldCheck(path='answer', normalize='trim_lower')])
    out = st.evaluate(st.StructuredOutput(scorer=scorer), 'qa', '{"reasoning": "r", "answer": "PARIS"}', 'Paris')
    assert out['ok'] is True and out['expected'] == 'Paris'


@pytest.mark.parametrize('compare,actual,expected,ok', [
    ('subset', ['a'], ['a', 'b'], True),
    ('subset', ['a', 'z'], ['a', 'b'], False),
    ('superset', ['a', 'b', 'c'], ['a', 'b'], True),
    ('superset', ['a'], ['a', 'b'], False),
    ('set', 'b, a', ['a', 'b'], True),
    ('number', '1,234', 1234, True),
    ('number', 'n/a', 1, False),
    ('exact', 5, '5', True),
    ('exact', True, 'true', True),
    ('exact', {'k': 1}, {'k': 1}, True),
    ('regex', 'abc-123', r'\d{3}$', True),
    ('regex', 'abc', '(', False),
])
def test_field_compare_modes(compare, actual, expected, ok):
    assert st.compare_field(st.FieldCheck(path='x', compare=compare), actual, expected)[0] is ok


def test_json_valid_and_schema_scorers():
    valid = st.StructuredOutput(scorer=st.JsonScorer(type='json_valid'))
    assert st.evaluate(valid, 'qa', 'nope')['category'] == 'invalid_json'
    assert st.evaluate(valid, 'qa', '{"anything": 1}')['ok'] is True  # schema problems do not count here
    schema = st.StructuredOutput(scorer=st.JsonScorer(type='json_schema'))
    bad = st.evaluate(schema, 'mcq', '{"reasoning": "r", "answer": "E", "extra": 1}', choices=['a', 'b'])
    assert bad['ok'] is False and bad['category'] == 'schema_mismatch'
    assert sorted(e['message'] for e in bad['errors']) == [
        "'E' is not one of ['A', 'B']", "Additional properties are not allowed ('extra' was unexpected)"]
    assert st.evaluate(schema, 'mcq', '{"reasoning": "r", "answer": "B"}', choices=['a', 'b'])['ok'] is True


def test_without_scorer_the_metrics_decide():
    settings = st.StructuredOutput()
    check = st.evaluate(settings, 'mcq', '{"reasoning": "r", "answer": "B"}', 'B', ['x', 'y'], 'prompt_fallback',
                        'not supported')
    assert check['ok'] is None and check['answer'] == 'B' and check['fallback_reason'] == 'not supported'
    assert st.mark_answer(dict(check, errors=[]), 0.0)['category'] == 'wrong_answer'
    assert st.mark_answer(dict(check, errors=[]), 1.0)['ok'] is True
    broken = st.evaluate(settings, 'mcq', 'B', 'B', ['x', 'y'])
    assert broken['category'] == 'invalid_json' and st.mark_answer(broken, 0.0)['category'] == 'invalid_json'


@pytest.mark.parametrize('value,kind,text', [
    ('b', 'mcq', 'B'), ('(C) because', 'mcq', 'C'), ('B.', 'mcq', 'B'), (' Paris ', 'qa', 'Paris'), (5, 'qa', '5'),
    (2.5, 'qa', '2.5'), (True, 'qa', 'true'), (None, 'qa', ''), (['a'], 'qa', '["a"]'),
])
def test_answer_text(value, kind, text):
    assert st.answer_text(value, kind) == text


# ------------------------------------------------------------------ tool calls

TOOLS = [{'type': 'function', 'function': {
    'name': 'get_weather', 'parameters': {'type': 'object', 'properties': {
        'city': {'type': 'string'}, 'unit': {'type': 'string', 'enum': ['celsius', 'fahrenheit']},
        'days': {'type': 'integer'}}, 'required': ['city']}}},
    {'type': 'function', 'function': {'name': 'get_time', 'parameters': {
        'type': 'object', 'properties': {'timezone': {'type': 'string'}}}}}]


def call(name, **args):
    return {'name': name, 'arguments': args}


def test_tool_call_exact_match_accepts_openai_shapes():
    expected = [{'type': 'function', 'function': {'name': 'get_weather', 'arguments': '{"city": "Paris"}'}}]
    out = tm.match([call('get_weather', city=' Paris ')], expected, None, TOOLS)
    assert out == {'kind': 'tool_call', 'mode': 'tools', 'fallback_reason': None, 'parsed': None, 'parse_error': None,
                   'parse_how': None, 'answer': None, 'actual_calls': [call('get_weather', city=' Paris ')],
                   'expected_calls': [call('get_weather', city='Paris')], 'expect_call': True, 'expected': None,
                   'ok': True, 'value': 1.0, 'partial': None, 'category': None, 'errors': []}


def test_no_call_expected():
    assert tm.match([], [], False, TOOLS)['ok'] is True
    out = tm.match([call('get_time', timezone='UTC')], None, False, TOOLS)
    assert out['category'] == 'unexpected_call' and out['errors'][0]['actual'] == ['get_time']
    assert tm.match([], [call('get_weather', city='x')], None, TOOLS)['category'] == 'missing_call'


def test_wrong_function_and_arguments():
    assert tm.match([call('get_time')], [call('get_weather', city='Paris')], None, TOOLS)['category'] == \
        'wrong_function'
    out = tm.match([call('get_weather', city='Paris', unit='celsius')],
                   [call('get_weather', city='Paris', unit='fahrenheit')], None, TOOLS)
    assert out['category'] == 'wrong_arguments'
    assert out['errors'] == [{'category': 'wrong_arguments', 'path': 'get_weather.unit', 'message': 'values differ',
                              'expected': 'fahrenheit', 'actual': 'celsius'}]
    missing = tm.match([call('get_weather')], [call('get_weather', city='Paris')], None, TOOLS, {'validate_schema': False})
    assert missing['errors'][0]['message'] == 'argument missing'
    extra = tm.match([call('get_weather', city='Paris', days=3)], [call('get_weather', city='Paris')], None, TOOLS)
    assert extra['errors'][0]['message'] == 'unexpected argument'
    assert tm.match([call('get_weather', city='Paris', days=3)], [call('get_weather', city='Paris')], None, TOOLS,
                    {'allow_extra_args': True})['ok'] is True


def test_loose_and_strict_types_tolerance_normalisation_ignored_fields():
    expected = [call('get_weather', city='Paris', days=3)]
    assert tm.match([call('get_weather', city='paris', days='3')], expected, None, TOOLS,
                    {'string_normalize': 'trim_lower', 'validate_schema': False})['ok'] is True
    strict = tm.match([call('get_weather', city='Paris', days='3')], expected, None, TOOLS,
                      {'arguments': 'strict', 'validate_schema': False})
    assert strict['errors'][0]['message'] == 'type str instead of int'
    assert tm.match([call('get_weather', city='Paris', days=3.0000001)], expected, None, TOOLS,
                    {'validate_schema': False})['ok'] is True
    assert tm.match([call('get_weather', city='Paris', days=3.2)], expected, None, TOOLS,
                    {'number_tolerance': 0.5, 'validate_schema': False})['ok'] is True
    assert tm.match([call('get_weather', city='Lyon', days=3)], expected, None, TOOLS,
                    {'ignore_fields': ['city']})['ok'] is True
    assert tm.match([call('get_weather', city='Paris', days=3)], [call('get_weather', city='Paris', days=3)],
                    None, TOOLS, {'string_normalize': 'none'})['ok'] is True


def test_order_extra_calls_and_counts():
    expected = [call('get_weather', city='Berlin'), call('get_weather', city='Rome')]
    swapped = [call('get_weather', city='Rome'), call('get_weather', city='Berlin')]
    assert tm.match(swapped, expected, None, TOOLS)['ok'] is True
    strict = tm.match(swapped, expected, None, TOOLS, {'order': 'strict'})
    assert strict['category'] == 'order_mismatch'
    extra = tm.match(expected + [call('get_time')], expected, None, TOOLS)
    assert extra['category'] == 'call_count' and 'extra call' in extra['errors'][0]['message']
    assert tm.match(expected + [call('get_time')], expected, None, TOOLS, {'allow_extra_calls': True})['ok'] is True
    assert tm.match(expected[:1], expected, None, TOOLS)['category'] == 'call_count'


def test_invalid_arguments_and_schema_violation():
    raw = [{'function': {'name': 'get_weather', 'arguments': '{"city": '}}]
    out = tm.match(raw, [call('get_weather', city='Paris')], None, TOOLS)
    assert out['category'] == 'invalid_arguments'
    no_truth = tm.match([call('get_weather', city='Paris', unit='kelvin')], [], True, TOOLS)
    assert no_truth['category'] == 'schema_violation' and no_truth['errors'][0]['path'] == 'get_weather.unit'
    assert tm.match([call('get_weather', city='Paris')], [], True, TOOLS)['ok'] is True
    assert tm.match([call('send_mail')], [], True, TOOLS)['category'] == 'wrong_function'


def test_normalize_tools_and_calls_errors():
    assert tm.normalize_tools({'name': 'f'}) == [{'type': 'function', 'function': {
        'name': 'f', 'parameters': {'type': 'object', 'properties': {}}}}]
    for bad, message in ((None, 'non-empty list'), ('[', 'not JSON'), ([{'function': {}}], 'no function name'),
                         ([{'name': 'f', 'parameters': 3}], 'JSON Schema object')):
        with pytest.raises(ValueError, match=message):
            tm.normalize_tools(bad)
    assert tm.normalize_calls('') == [] and tm.normalize_calls({'name': 'f'}) == [
        {'name': 'f', 'arguments': {}, 'parse_error': None}]
    with pytest.raises(ValueError, match='needs a function name'):
        tm.normalize_calls([{'arguments': {}}])
