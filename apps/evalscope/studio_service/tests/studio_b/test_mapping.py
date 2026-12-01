"""Field mapping and file reading: good rows, every kind of bad row, subset names, suggestions."""

import json

import pytest

from evalscope_studio.benchmarks.mapping import (Mapping, PromptConfig, SubsetNamer, build_records, map_row,
                                                 mapping_problems, rendered_messages, suggest_mapping)
from evalscope_studio.benchmarks.readers import ColumnStats, FileProblem, iter_rows


def M(**kw):
    return Mapping.model_validate(kw)


def write(tmp_path, name, data):
    path = tmp_path / name
    path.write_bytes(data if isinstance(data, bytes) else data.encode())
    return str(path)


# ------------------------------------------------------------------ readers


def test_jsonl_rows_report_bad_lines_and_skip_blank(tmp_path):
    path = write(tmp_path, 'a.jsonl', '{"q": "x"}\n\n{bad\n[1, 2]\n{"q": "y"}\n')
    assert list(iter_rows(path)) == [
        (1, {'q': 'x'}, None),
        (3, None, 'invalid JSON: Expecting property name enclosed in double quotes (column 2)'),
        (4, None, 'expected a JSON object, got list'),
        (5, {'q': 'y'}, None),
    ]


def test_csv_with_bom_extra_cells_and_tsv(tmp_path):
    path = write(tmp_path, 'a.csv', '﻿q,a\n1,2\n3,4,5\n')
    assert list(iter_rows(path)) == [(2, {'q': '1', 'a': '2'}, None), (3, None, 'row has more cells than the header')]
    tsv = write(tmp_path, 'b.tsv', 'q\ta\nx\ty\n')
    assert list(iter_rows(tsv)) == [(2, {'q': 'x', 'a': 'y'}, None)]


def test_json_array_and_file_level_problems(tmp_path):
    assert list(iter_rows(write(tmp_path, 'a.json', '[{"q": 1}, 2]'))) == [
        (1, {'q': 1}, None), (2, None, 'item 2: expected a JSON object, got int')]
    for name, data, code in [('b.json', '{"q": 1}', 'benchmark.unsupported_file'),
                             ('c.jsonl', '   \n', 'benchmark.empty_file'),
                             ('d.csv', b'q\n\xff\xfe\n', 'benchmark.bad_encoding'),
                             ('e.csv', 'q,q\n1,2\n', 'benchmark.unsupported_file')]:
        with pytest.raises(FileProblem) as exc:
            list(iter_rows(write(tmp_path, name, data)))
        assert exc.value.code == code, name


def test_column_stats_union_types_examples_and_distinct():
    stats = ColumnStats()
    for row in [{'qid': 'q1', 'topic': 'geo', 'n': 1}, {'qid': 'q2', 'topic': 'geo', 'n': None},
                {'qid': 'q3', 'topic': 'math', 'opts': ['a', 'b']}]:
        stats.add(row)
    assert stats.result() == [
        {'name': 'qid', 'types': ['string'], 'non_empty': 3, 'examples': ['q1', 'q2', 'q3']},
        {'name': 'topic', 'types': ['string'], 'non_empty': 3, 'examples': ['geo', 'math'], 'distinct': 2},
        {'name': 'n', 'types': ['number'], 'non_empty': 1, 'examples': [1]},
        {'name': 'opts', 'types': ['list'], 'non_empty': 1, 'examples': [['a', 'b']]},
    ]


# ------------------------------------------------------------------ mapping rules

ROW = {'qid': 'q1', 'prompt': 'What is 2 + 3?', 'gold': ' 5 ', 'topic': '数学', 'sys': 'Be brief.', 'extra': [1, 2]}


def test_qa_template_reference_system_and_whole_row_kept():
    rec = map_row('qa', M(input={'template': 'Q: {prompt} ({extra})'}, reference={'field': 'gold'},
                          system={'field': 'sys'}, id={'field': 'qid'}, subset={'field': 'topic'}), ROW)
    assert rec == {'input': 'Q: What is 2 + 3? ([1, 2])', 'target': '5', 'choices': None,
                   'system': 'Be brief.', 'id': 'q1', 'raw_subset': '数学', 'row': ROW}


def test_keep_fields_limits_the_source_row():
    rec = map_row('qa', M(input={'field': 'prompt'}, keep_fields=['qid']), ROW)
    assert rec['row'] == {'qid': 'q1'} and rec['target'] is None and rec['raw_subset'] == 'default'


@pytest.mark.parametrize('mapping, row, message', [
    ({'input': {'field': 'prompt'}}, {'q': 'x'}, 'column "prompt" is missing'),
    ({'input': {'field': 'prompt'}}, {'prompt': '  '}, 'column "prompt" is empty'),
    ({'input': {'template': '{a} {b}'}}, {'a': 'x'}, 'column "b" is missing'),
    ({'input': {'field': 'prompt'}, 'reference': {'field': 'gold'}}, {'prompt': 'x', 'gold': None},
     'column "gold" is empty'),
    ({'input': {'field': 'prompt'}, 'id': {'field': 'qid'}}, {'prompt': 'x', 'qid': ''}, 'column "qid" is empty'),
    ({'input': {'field': 'prompt'}, 'subset': {'field': 't'}}, {'prompt': 'x', 't': ''}, 'column "t" is empty'),
])
def test_bad_qa_rows(mapping, row, message):
    with pytest.raises(ValueError) as exc:
        map_row('qa', M(**mapping), row)
    assert str(exc.value) == message


MCQ_ROW = {'stem': 'Pick', 'o1': 'red', 'o2': 'blue', 'o3': '', 'o4': 'green', 'right': 'blue'}


@pytest.mark.parametrize('fmt, value, letter', [('text', 'blue', 'B'), ('letter', 'c', 'C'), ('letter', 'B.', 'B'),
                                                ('index', '0', 'A'), ('index', 2, 'C')])
def test_mcq_answer_formats_and_empty_options_skipped(fmt, value, letter):
    rec = map_row('mcq', M(input={'field': 'stem'}, choices={'fields': ['o1', 'o2', 'o3', 'o4']},
                           answer={'field': 'right', 'format': fmt}), dict(MCQ_ROW, right=value))
    assert rec['choices'] == ['red', 'blue', 'green'] and rec['target'] == letter


@pytest.mark.parametrize('options, choices', [(['a', ' b '], ['a', 'b']), ('a|b| |c', ['a', 'b', 'c']),
                                              ('["x", "y"]', ['x', 'y'])])
def test_mcq_list_column_forms(options, choices):
    rec = map_row('mcq', M(input={'field': 'stem'}, choices={'field': 'opts'}, answer={'field': 'a'}),
                  {'stem': 's', 'opts': options, 'a': 'A'})
    assert rec['choices'] == choices


@pytest.mark.parametrize('row, message', [
    (dict(MCQ_ROW, right='purple'), 'answer "purple" is not one of the options'),
    (dict(MCQ_ROW, o2='', o4=''), '1 options; 2-10 are needed'),
    (dict(MCQ_ROW, right=''), 'column "right" is empty'),
])
def test_bad_mcq_rows(row, message):
    with pytest.raises(ValueError) as exc:
        map_row('mcq', M(input={'field': 'stem'}, choices={'fields': ['o1', 'o2', 'o3', 'o4']},
                         answer={'field': 'right', 'format': 'text'}), row)
    assert str(exc.value) == message


def test_bad_letter_and_index_answers():
    mapping = M(input={'field': 'stem'}, choices={'fields': ['o1', 'o2']}, answer={'field': 'a', 'format': 'letter'})
    with pytest.raises(ValueError, match='is not one of A-B'):
        map_row('mcq', mapping, {'stem': 's', 'o1': 'x', 'o2': 'y', 'a': 'C'})
    mapping = M(input={'field': 'stem'}, choices={'fields': ['o1', 'o2']}, answer={'field': 'a', 'format': 'index'})
    with pytest.raises(ValueError, match='out of range 0-1'):
        map_row('mcq', mapping, {'stem': 's', 'o1': 'x', 'o2': 'y', 'a': '2'})
    with pytest.raises(ValueError, match='not an option index'):
        map_row('mcq', mapping, {'stem': 's', 'o1': 'x', 'o2': 'y', 'a': 'B'})


def test_mapping_model_rejects_ambiguous_shapes():
    for bad in [{'input': {'field': 'a', 'template': '{a}'}}, {'input': {}},
                {'input': {'field': 'a'}, 'choices': {'fields': ['x']}}, {'input': {'field': 'a'}, 'bogus': 1},
                {'input': {'field': 'a'}, 'answer': {'field': 'x', 'format': 'roman'}}]:
        with pytest.raises(Exception):
            M(**bad)


def test_structural_problems_name_the_path():
    problems = mapping_problems('mcq', M(input={'template': 'no columns'}, reference={'field': 'nope'},
                                         id={'field': 'qid'}), PromptConfig(prompt_template='{question} only'),
                                ['qid', 'q'])
    assert [(p['path'], p['message']) for p in problems] == [
        ('mapping.input.template', 'template uses no {column}'),
        ('mapping.reference.field', 'column "nope" not found'),
        ('mapping.choices', 'multiple-choice benchmarks need choices'),
        ('mapping.answer', 'multiple-choice benchmarks need an answer column'),
        ('prompt.prompt_template', 'a multiple-choice template needs {question} and {choices}'),
    ]
    qa = mapping_problems('qa', M(input={'field': 'q'}, answer={'field': 'q'}),
                          PromptConfig(prompt_template='{question} {other}'), ['q'])
    assert [p['path'] for p in qa] == ['mapping.answer', 'prompt.prompt_template']
    assert 'cannot be filled' in qa[1]['message']


def test_subset_names_are_normalised_without_merging():
    namer = SubsetNamer()
    assert namer('Geo Graphy') == 'geo_graphy'
    assert namer('geo-graphy') == 'geo-graphy'
    assert namer('数学') == '数学' and namer('语文 2') == '语文_2' and namer('数学') == '数学'
    assert namer('unit_test') == 'unit-test'
    assert namer('Geo/Graphy') == 'geo_graphy_' + __import__('hashlib').sha1(b'Geo/Graphy').hexdigest()[:6]
    assert namer('...').startswith('s_') and namer('../etc') == 'etc'


def test_build_records_ids_duplicates_and_errors():
    rows = [(1, {'q': 'a', 'id': 'x'}, None), (2, None, 'invalid JSON'), (3, {'q': 'b', 'id': 'x'}, None),
            (4, {'q': '', 'id': 'y'}, None)]
    records, errors, count = build_records('qa', M(input={'field': 'q'}, id={'field': 'id'}), [('f.jsonl', rows)])
    assert [r['id'] for r in records] == ['x'] and count == 3
    assert errors == [{'file': 'f.jsonl', 'line': 2, 'message': 'invalid JSON'},
                      {'file': 'f.jsonl', 'line': 3, 'message': 'duplicate id "x" (first at f.jsonl:1)'},
                      {'file': 'f.jsonl', 'line': 4, 'message': 'column "q" is empty'}]
    no_id, _, _ = build_records('qa', M(input={'field': 'q'}), [('f.jsonl', [(7, {'q': 'a'}, None)])])
    assert no_id[0]['id'] == 'f.jsonl:7' and no_id[0]['subset'] == 'default'


def test_rendered_messages_match_runtime_templates():
    qa = {'input': 'What?', 'choices': None, 'system': None}
    assert rendered_messages('qa', qa, PromptConfig(prompt_template='请回答：{question}', system_prompt='S')) == [
        {'role': 'system', 'content': 'S'}, {'role': 'user', 'content': '请回答：What?'}]
    row_system = dict(qa, system='Row system')
    first = rendered_messages('qa', row_system, PromptConfig(system_prompt='S'))[0]
    assert first == {'role': 'system', 'content': 'Row system'}
    mcq = rendered_messages('mcq', {'input': 'Pick', 'choices': ['x', 'y'], 'system': None}, PromptConfig())
    assert len(mcq) == 1 and 'A) x\nB) y' in mcq[0]['content'] and 'Pick' in mcq[0]['content']


def test_suggestion_matches_contract_example():
    columns = [{'name': n} for n in ('qid', 'prompt', 'gold', 'topic')]
    assert suggest_mapping(columns) == {'kind': 'qa', 'mapping': {'input': {'field': 'prompt'},
                                                                  'reference': {'field': 'gold'},
                                                                  'id': {'field': 'qid'}}}
    mcq = suggest_mapping([{'name': n} for n in ('question', 'A', 'B', 'C', 'answer', 'category')])
    assert mcq == {'kind': 'mcq', 'mapping': {'input': {'field': 'question'}, 'choices': {'fields': ['A', 'B', 'C']},
                                              'answer': {'field': 'answer', 'format': 'letter'},
                                              'subset': {'field': 'category'}}}
    assert json.dumps(suggest_mapping([{'name': 'x'}])) == '{"kind": "qa", "mapping": {}}'
    chinese = suggest_mapping([{'name': n} for n in ('编号', '问题', '标准答案', '类别')])
    assert chinese['mapping'] == {'input': {'field': '问题'}, 'reference': {'field': '标准答案'},
                                  'id': {'field': '编号'}, 'subset': {'field': '类别'}}
