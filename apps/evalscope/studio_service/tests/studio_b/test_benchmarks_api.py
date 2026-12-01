"""Custom benchmark routes: uploads, preview, CRUD, rows, downloads, errors (api.md §9)."""

import io
import json
import os
import tarfile
import zipfile

from conftest import FAQ_JSONL, FAQ_MAPPING, H, QUIZ_CSV, QUIZ_MAPPING, SCORER_CODE, create_benchmark


def zip_bytes(files):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, 'w') as zf:
        for name, data in files:
            zf.writestr(name, data)
    return buf.getvalue()


def tar_with_link():
    buf = io.BytesIO()
    with tarfile.open(fileobj=buf, mode='w:gz') as tf:
        info = tarfile.TarInfo('evil.jsonl')
        info.type = tarfile.SYMTYPE
        info.linkname = '/etc/passwd'
        tf.addfile(info)
    return buf.getvalue()


def error_of(resp):
    body = resp.get_json()
    assert set(body) == {'error'} and set(body['error']) == {'code', 'message', 'params', 'details'}
    return body['error']


# ------------------------------------------------------------------ uploads


def test_upload_jsonl_reports_files_columns_and_suggestion(api, dirs):
    resp = api.upload([('faq.jsonl', FAQ_JSONL)])
    assert resp.status_code == 201
    body = resp.get_json()
    assert body['upload_id'].startswith('up_') and len(body['upload_id']) == 13
    assert body['files'] == [{'name': 'faq.jsonl', 'size_bytes': len(FAQ_JSONL), 'rows': 3, 'format': 'jsonl',
                              'errors': []}]
    assert body['columns'][:2] == [
        {'name': 'qid', 'types': ['string'], 'non_empty': 3, 'examples': ['q1', 'q2', 'q3']},
        {'name': 'prompt', 'types': ['string'], 'non_empty': 3,
         'examples': ['What is the capital of France?', 'What is 2 + 3?', 'Which is the largest planet?']}]
    assert body['columns'][3] == {'name': 'topic', 'types': ['string'], 'non_empty': 3, 'examples': ['geo', 'math'],
                                  'distinct': 2}
    assert body['suggested'] == {'kind': 'qa', 'mapping': {'input': {'field': 'prompt'},
                                                           'reference': {'field': 'gold'}, 'id': {'field': 'qid'}}}
    assert os.path.isfile(os.path.join(dirs['lib'], '.uploads', body['upload_id'], 'files', 'faq.jsonl'))
    again = api.get('/benchmarks/uploads/' + body['upload_id']).get_json()
    assert again == body


def test_upload_archive_and_multiple_files_union_columns(api):
    data = zip_bytes([('pack/a.jsonl', '{"q": "x", "a": "1"}\n'), ('pack/b.csv', 'q,b\ny,2\n'),
                      ('pack/readme.txt', 'ignored'), ('__MACOSX/._a.jsonl', 'junk')])
    body = api.upload([('pack.zip', data), ('c.json', b'[{"q": "z", "c": 3}]')]).get_json()
    assert [f['name'] for f in body['files']] == ['a.jsonl', 'b.csv', 'c.json']
    assert [c['name'] for c in body['columns']] == ['q', 'a', 'b', 'c']


def test_upload_errors(api):
    cases = [
        ([('notes.txt', b'hi')], 400, 'benchmark.unsupported_file'),
        ([('empty.jsonl', b'\n')], 400, 'benchmark.empty_file'),
        ([('latin.csv', b'q\n\xe9t\xe9\n')], 400, 'benchmark.bad_encoding'),
        ([('evil.tar.gz', tar_with_link())], 400, 'benchmark.unsafe_archive'),
        ([('trav.zip', zip_bytes([('../x.jsonl', '{}')]))], 400, 'benchmark.unsafe_archive'),
        ([('none.zip', zip_bytes([('a.txt', 'x')]))], 400, 'benchmark.unsupported_file'),
        ([('a.jsonl', b'{"q":1}\n'), ('a.jsonl', b'{"q":2}\n')], 400, 'benchmark.unsupported_file'),
    ]
    for files, status, code in cases:
        resp = api.upload(files)
        assert resp.status_code == status, files
        assert error_of(resp)['code'] == code, files
    assert error_of(api.upload([('latin.csv', b'q\n\xe9\n')]))['params'] == {'name': 'latin.csv'}


def test_upload_row_errors_are_listed_not_fatal(api):
    body = api.upload([('a.jsonl', b'{"q": 1}\nnot json\n')]).get_json()
    assert body['files'][0]['rows'] == 1
    assert body['files'][0]['errors'] == [{'file': 'a.jsonl', 'line': 2,
                                           'message': 'invalid JSON: Expecting value (column 1)'}]


def test_upload_limits_headers_and_media_type(api, monkeypatch):
    monkeypatch.setenv('EVALSCOPE_DATASET_UPLOAD_MAX_BYTES', '100')
    resp = api.upload([('big.jsonl', b'{"q": "' + b'x' * 200 + b'"}\n')])
    assert resp.status_code == 413
    assert error_of(resp) == {'code': 'studio.too_large', 'message': 'Upload is larger than 100 bytes',
                              'params': {'limit_bytes': 100}, 'details': []}
    assert error_of(api.upload([('a.jsonl', b'{}')], headers={}))['code'] == 'studio.client_header_required'
    resp = api.client.post('/api/v1/studio/benchmarks/uploads', data='{}', content_type='application/json', headers=H)
    assert resp.status_code == 415 and error_of(resp)['code'] == 'studio.unsupported_media_type'
    resp = api.client.post('/api/v1/studio/benchmarks/uploads', data={}, content_type='multipart/form-data', headers=H)
    assert resp.status_code == 400 and error_of(resp)['code'] == 'studio.invalid_request'


def test_unknown_or_expired_upload(api, dirs):
    assert error_of(api.get('/benchmarks/uploads/up_aaaaaaaaaa'))['code'] == 'studio.not_found'
    assert api.get('/benchmarks/uploads/../../etc').status_code == 404
    up = api.upload([('faq.jsonl', FAQ_JSONL)]).get_json()['upload_id']
    meta_path = os.path.join(dirs['lib'], '.uploads', up, 'meta.json')
    meta = json.load(open(meta_path))
    meta['expires_at'] = '2000-01-01T00:00:00+00:00'
    json.dump(meta, open(meta_path, 'w'))
    resp = api.get('/benchmarks/uploads/' + up)
    assert resp.status_code == 400 and error_of(resp)['code'] == 'benchmark.upload_expired'
    assert not os.path.exists(os.path.dirname(meta_path))


# ------------------------------------------------------------------ preview


def test_preview_literal(api):
    up = api.upload([('faq.jsonl', FAQ_JSONL)]).get_json()['upload_id']
    resp = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'qa', 'mapping': FAQ_MAPPING,
                                            'prompt': {'prompt_template': '{question}', 'system_prompt': None},
                                            'limit': 1})
    assert resp.status_code == 200
    assert resp.get_json() == {
        'rows': [{'line': 1, 'file': 'faq.jsonl', 'ok': True,
                  'record': {'id': 'q1', 'subset': 'geo', 'input': '请简要回答：What is the capital of France?',
                             'target': 'Paris', 'choices': None},
                  'rendered_messages': [{'role': 'user', 'content': '请简要回答：What is the capital of France?'}],
                  'error': None}],
        'subsets': {'geo': 2, 'math': 1}, 'total_rows': 3, 'error_count': 0, 'errors': []}


def test_preview_mcq_and_bad_rows_in_order(api):
    data = QUIZ_CSV + b'm4,Bad row,a,b,c,zzz\n'
    up = api.upload([('quiz.csv', data)]).get_json()['upload_id']
    body = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'mcq', 'mapping': QUIZ_MAPPING,
                                            'limit': 10}).get_json()
    assert [(r['line'], r['ok']) for r in body['rows']] == [(2, True), (3, True), (4, True), (5, False)]
    assert body['rows'][3] == {'line': 5, 'file': 'quiz.csv', 'ok': False, 'record': None, 'rendered_messages': None,
                               'error': 'answer "zzz" is not one of the options'}
    assert body['rows'][0]['record'] == {'id': 'm1', 'subset': 'default', 'input': 'What is the boiling point of '
                                         'water in C?', 'target': 'B', 'choices': ['90', '100', '110']}
    assert 'A) 90\nB) 100\nC) 110' in body['rows'][0]['rendered_messages'][0]['content']
    assert body['error_count'] == 1 and body['total_rows'] == 4


def test_preview_validation_errors(api):
    up = api.upload([('faq.jsonl', FAQ_JSONL)]).get_json()['upload_id']
    resp = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'qa',
                                            'mapping': {'input': {'field': 'prompt'}, 'reference': {'field': 'label'}}})
    assert resp.status_code == 400
    assert error_of(resp) == {'code': 'benchmark.mapping_invalid', 'message': 'The field mapping does not fit the data',
                              'params': {}, 'details': [{'path': 'mapping.reference.field',
                                                         'message': 'column "label" not found', 'file': None,
                                                         'line': None}]}
    bad = api.post('/benchmarks/preview', {'upload_id': up, 'kind': 'essay', 'mapping': FAQ_MAPPING})
    assert error_of(bad)['code'] == 'studio.invalid_request' and error_of(bad)['details'][0]['path'] == 'kind'
    assert error_of(api.post('/benchmarks/preview', {'kind': 'qa', 'mapping': FAQ_MAPPING}))['code'] == \
        'studio.invalid_request'
    assert api.post('/benchmarks/preview', [1, 2]).status_code == 400
    resp = api.client.post('/api/v1/studio/benchmarks/preview', data='x', content_type='text/plain', headers=H)
    assert resp.status_code == 415


# ------------------------------------------------------------------ CRUD


def test_create_get_list_literal(api, dirs):
    created = create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    assert created['registry_name'] == 'studio_faq' and created['revision'] == 1
    assert created['files'] == [{'name': 'faq.jsonl', 'size_bytes': len(FAQ_JSONL), 'rows': 3,
                                 'sha256': created['files'][0]['sha256'], 'format': 'jsonl'}]
    assert created['mapping'] == FAQ_MAPPING
    assert created['scoring'] == {'extractor_id': None, 'metrics': [], 'scorer': None, 'judge_template_id': None}
    mat = created['materialized']
    assert {k: mat[k] for k in ('ok', 'spec_revision', 'subsets', 'error_count', 'errors')} == {
        'ok': True, 'spec_revision': 1, 'subsets': {'geo': 2, 'math': 1}, 'error_count': 0, 'errors': []}
    root = os.path.join(dirs['lib'], 'benchmarks', 'faq')
    assert sorted(os.listdir(root)) == ['data', 'data.meta.json', 'source', 'spec.json']
    assert sorted(os.listdir(os.path.join(root, 'data'))) == ['geo.jsonl', 'math.jsonl']
    first = json.loads(open(os.path.join(root, 'data', 'geo.jsonl')).readline())
    assert first['row'] == {'qid': 'q1', 'prompt': 'What is the capital of France?', 'gold': 'Paris', 'topic': 'geo',
                            'must': 'Paris'}
    assert api.get('/benchmarks/faq').get_json() == created
    # the detail carries the source files' columns, same shape as the upload's
    assert [c['name'] for c in created['columns']] == ['qid', 'prompt', 'gold', 'topic', 'must']
    assert created['columns'][3] == {'name': 'topic', 'types': ['string'], 'non_empty': 3,
                                     'examples': ['geo', 'math'], 'distinct': 2}
    items = api.get('/benchmarks').get_json()['items']
    assert len(items) == 1 and 'mapping' not in items[0] and 'errors' not in items[0]['materialized']
    assert 'columns' not in items[0]
    assert api.get('/benchmarks?kind=mcq').get_json() == {'items': []}
    assert api.get('/benchmarks?q=FA').get_json()['items'][0]['name'] == 'faq'
    assert api.get('/benchmarks?kind=x').status_code == 400
    assert not os.listdir(os.path.join(dirs['lib'], '.uploads'))


def test_create_conflicts_and_bad_names(api):
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    up = api.upload([('faq.jsonl', FAQ_JSONL)]).get_json()['upload_id']
    body = {'name': 'faq', 'kind': 'qa', 'upload_id': up, 'mapping': FAQ_MAPPING}
    resp = api.post('/benchmarks', body)
    assert resp.status_code == 409 and error_of(resp)['params'] == {'kind': 'benchmark', 'id': 'faq'}
    for name in ('FAQ', '../x', '-x', 'a' * 65, ''):
        resp = api.post('/benchmarks', dict(body, name=name))
        assert resp.status_code == 400 and error_of(resp)['code'] == 'studio.invalid_name', name
    resp = api.post('/benchmarks', dict(body, name='other', scoring={'scorer': 'nope', 'metrics': ['BLEU']}))
    assert resp.status_code == 400
    assert [d['path'] for d in error_of(resp)['details']] == ['scoring.scorer']
    resp = api.post('/benchmarks', dict(body, name='other', kind='mcq', scoring={'metrics': ['BLEU']}))
    assert [d['path'] for d in error_of(resp)['details']] == ['scoring.metrics.0']


def test_scorer_report_metric_replaces_the_same_builtin_metric(api):
    """The editor suggests accuracy; a scorer reporting accuracy replaces it instead of a 400 or a duplicate."""
    assert api.post('/scorers', {'name': 'sc', 'report_metric': 'accuracy', 'code': SCORER_CODE}).status_code == 201
    created = create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING, scoring={
        'extractor_id': None, 'metrics': ['accuracy', 'BLEU'], 'scorer': 'sc', 'judge_template_id': None})
    assert created['scoring'] == {'extractor_id': None, 'metrics': ['BLEU'], 'scorer': 'sc', 'judge_template_id': None}
    body = api.put('/benchmarks/faq', {'revision': 1, 'scoring': {'metrics': ['accuracy'], 'scorer': 'sc'}}).get_json()
    assert body['scoring']['metrics'] == []
    from evalscope_studio.benchmarks import store
    assert [e['metrics'] for e in store.catalog_entries()] == [['accuracy']]


def test_create_with_row_errors_is_saved_but_not_ok(api):
    data = QUIZ_CSV + b'm4,Bad row,a,b,c,zzz\nm1,Duplicate,a,b,c,a\n'
    created = create_benchmark(api, 'quiz', 'mcq', [('quiz.csv', data)], QUIZ_MAPPING)
    assert created['materialized']['ok'] is False and created['materialized']['error_count'] == 2
    assert created['materialized']['errors'] == [
        {'file': 'quiz.csv', 'line': 5, 'message': 'answer "zzz" is not one of the options'},
        {'file': 'quiz.csv', 'line': 6, 'message': 'duplicate id "m1" (first at quiz.csv:2)'}]
    rows = api.get('/benchmarks/quiz/rows?errors_only=1').get_json()
    assert rows == {'items': [{'line': 5, 'file': 'quiz.csv', 'record': None,
                               'error': 'answer "zzz" is not one of the options'},
                              {'line': 6, 'file': 'quiz.csv', 'record': None,
                               'error': 'duplicate id "m1" (first at quiz.csv:2)'}],
                    'page': 1, 'page_size': 20, 'total': 2}


def test_rows_files_and_export(api):
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    page = api.get('/benchmarks/faq/rows?page=2&page_size=2').get_json()
    assert page == {'items': [{'line': 2, 'file': 'faq.jsonl',
                               'record': {'id': 'q2', 'subset': 'math', 'input': '请简要回答：What is 2 + 3?',
                                          'target': '5', 'choices': None}, 'error': None}],
                    'page': 2, 'page_size': 2, 'total': 3}
    assert api.get('/benchmarks/faq/rows?subset=geo').get_json()['total'] == 2
    assert api.get('/benchmarks/faq/rows?page_size=500').status_code == 400
    assert api.get('/benchmarks/faq/rows?errors_only=yes').status_code == 400
    resp = api.get('/benchmarks/faq/files/faq.jsonl')
    assert resp.status_code == 200 and resp.data == FAQ_JSONL
    assert 'attachment' in resp.headers['Content-Disposition']
    assert api.get('/benchmarks/faq/files/..%2Fspec.json').status_code == 404
    assert error_of(api.get('/benchmarks/faq/files/nope.csv'))['code'] == 'studio.not_found'
    resp = api.get('/benchmarks/faq/export?format=jsonl')
    assert resp.mimetype == 'application/zip'
    names = zipfile.ZipFile(io.BytesIO(resp.data)).namelist()
    assert names == ['geo.jsonl', 'math.jsonl']
    assert api.get('/benchmarks/faq/export?format=csv').status_code == 400
    assert error_of(api.get('/benchmarks/nope'))['params'] == {'kind': 'benchmark', 'id': 'nope'}
    assert api.get('/benchmarks/nope/rows').status_code == 404


def test_update_revision_files_and_remap(api):
    created = create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    stale = api.put('/benchmarks/faq', {'revision': 7, 'display_name': 'x'})
    assert stale.status_code == 409 and error_of(stale)['params']['current']['revision'] == 1
    up = api.upload([('more.csv', b'qid,prompt,gold,topic,must\nq9,Extra?,yes,misc,y\n')]).get_json()['upload_id']
    resp = api.put('/benchmarks/faq', {'revision': 1, 'upload_id': up, 'display_name': '客服 FAQ'})
    body = resp.get_json()
    assert resp.status_code == 200 and body['revision'] == 2 and body['display_name'] == '客服 FAQ'
    assert [f['name'] for f in body['files']] == ['faq.jsonl', 'more.csv']
    assert body['materialized']['subsets'] == {'geo': 2, 'math': 1, 'misc': 1}
    assert body['materialized']['spec_revision'] == 2
    assert [c['name'] for c in body['columns']] == ['qid', 'prompt', 'gold', 'topic', 'must']
    # preview of pending removals: the saved faq.jsonl left out, nothing written
    preview = api.post('/benchmarks/preview', {'name': 'faq', 'remove_files': ['faq.jsonl'], 'kind': 'qa',
                                               'mapping': FAQ_MAPPING}).get_json()
    assert preview['total_rows'] == 1 and preview['subsets'] == {'misc': 1}
    assert preview['rows'][0]['file'] == 'more.csv'
    bad = api.post('/benchmarks/preview', {'name': 'faq', 'remove_files': ['x.csv'], 'kind': 'qa',
                                           'mapping': FAQ_MAPPING})
    assert bad.status_code == 400 and error_of(bad)['details'][0]['path'] == 'remove_files.0'
    bad = api.post('/benchmarks/preview', {'name': 'faq', 'remove_files': ['faq.jsonl', 'more.csv'], 'kind': 'qa',
                                           'mapping': FAQ_MAPPING})
    assert bad.status_code == 400 and error_of(bad)['details'][0]['path'] == 'remove_files'
    bad = api.post('/benchmarks/preview', {'upload_id': up, 'remove_files': ['faq.jsonl'], 'kind': 'qa',
                                           'mapping': FAQ_MAPPING})
    assert bad.status_code == 400 and error_of(bad)['details'][0]['path'] == 'remove_files'
    assert [f['name'] for f in api.get('/benchmarks/faq').get_json()['files']] == ['faq.jsonl', 'more.csv']
    body = api.put('/benchmarks/faq', {'revision': 2, 'remove_files': ['faq.jsonl'],
                                       'mapping': dict(FAQ_MAPPING, subset=None)}).get_json()
    assert [f['name'] for f in body['files']] == ['more.csv'] and body['materialized']['subsets'] == {'default': 1}
    bad = api.put('/benchmarks/faq', {'revision': 3, 'remove_files': ['more.csv']})
    assert bad.status_code == 400
    bad = api.put('/benchmarks/faq', {'revision': 3, 'remove_files': ['x.csv']})
    assert error_of(bad)['details'][0]['path'] == 'remove_files.0'
    bad = api.put('/benchmarks/faq', {'revision': 3, 'mapping': {'input': {'field': 'nope'}}})
    assert error_of(bad)['code'] == 'benchmark.mapping_invalid'
    assert api.get('/benchmarks/faq').get_json()['revision'] == 3
    assert api.put('/benchmarks/nope', {'revision': 1}).status_code == 404
    assert created['created_at'] == body['created_at']


def test_catalog_entries_for_the_core_catalog(api):
    from evalscope_studio.benchmarks.store import catalog_entries
    api.post('/scorers', {'name': 'sc', 'report_metric': 'accuracy',
                          'code': 'def score(a, b, c, d):\n    return 1\n'})
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING,
                     scoring={'extractor_id': None, 'metrics': ['BLEU'], 'scorer': 'sc', 'judge_template_id': None})
    create_benchmark(api, 'open', 'qa', [('faq.jsonl', FAQ_JSONL)], {'input': {'field': 'prompt'}})
    faq, open_qa = catalog_entries()
    assert faq == {'ref': 'custom:faq', 'name': 'studio_faq', 'pretty_name': 'FAQ', 'kind': 'custom', 'category': 'llm',
                   'tags': ['Custom', 'QA'], 'subsets': ['geo', 'math'], 'total_samples': 3, 'few_shot_num': 0,
                   'metrics': ['BLEU', 'accuracy'], 'dataset_id': None, 'cached': True, 'requires': [],
                   'judge_customizable': True, 'description': {'zh': '', 'en': ''}}
    assert open_qa['requires'] == ['judge'] and open_qa['metrics'] == ['accuracy']


def test_too_many_subsets(api):
    rows = '\n'.join(json.dumps({'q': f'x{i}', 's': f's{i}'}) for i in range(65)).encode()
    up = api.upload([('many.jsonl', rows)]).get_json()['upload_id']
    resp = api.post('/benchmarks', {'name': 'many', 'kind': 'qa', 'upload_id': up,
                                    'mapping': {'input': {'field': 'q'}, 'subset': {'field': 's'}}})
    assert resp.status_code == 400 and error_of(resp)['params'] == {'count': 65, 'limit': 64}
    assert error_of(resp)['code'] == 'benchmark.too_many_subsets'


def test_delete_and_in_use(api, dirs):
    create_benchmark(api, 'faq', 'qa', [('faq.jsonl', FAQ_JSONL)], FAQ_MAPPING)
    os.makedirs(os.path.join(dirs['lib'], 'templates'))
    tpl = {'id': 'tp_aaaaaaaaaa', 'kind': 'template', 'spec': {'benchmarks': [{'ref': 'custom:faq', 'args': {}}]}}
    json.dump(tpl, open(os.path.join(dirs['lib'], 'templates', 'tp_aaaaaaaaaa.json'), 'w'))
    resp = api.delete('/benchmarks/faq')
    assert resp.status_code == 409
    assert error_of(resp)['params'] == {'kind': 'benchmark', 'id': 'faq', 'used_by': ['tp_aaaaaaaaaa']}
    os.unlink(os.path.join(dirs['lib'], 'templates', 'tp_aaaaaaaaaa.json'))
    resp = api.delete('/benchmarks/faq')
    assert resp.status_code == 204 and resp.data == b''
    assert api.get('/benchmarks/faq').status_code == 404
    assert api.delete('/benchmarks/faq').status_code == 404
    assert error_of(api.delete('/benchmarks/faq', headers={}))['code'] == 'studio.client_header_required'
