"""Fixtures for the custom-benchmark, scoring and results tests.

The app here mounts the routes on a blueprint with the request rules of api.md §0.1/§0.2 (client
header, JSON media type, error shape) so the routes can be exercised the way the core serves them.
"""

import json
import os
import sys

import pytest
from flask import Blueprint, Flask, jsonify, request
from werkzeug.exceptions import HTTPException

sys.path.insert(0, os.path.abspath(os.path.join(os.path.dirname(__file__), '..', '..')))
sys.path.insert(0, os.path.dirname(__file__))

from evalscope_studio import _compat as core  # noqa: E402
from evalscope_studio.api.custom_routes import register_custom_routes  # noqa: E402

WRITE_METHODS = ('POST', 'PUT', 'PATCH', 'DELETE')
H = {'X-Studio-Client': '1'}


def make_app() -> Flask:
    app = Flask('studio-test')
    bp = Blueprint('studio_api', __name__, url_prefix='/api/v1/studio')

    @bp.before_request
    def rules():
        if request.method in WRITE_METHODS:
            if request.headers.get('X-Studio-Client') != '1':
                raise core.StudioError(403, 'studio.client_header_required', 'Write requests need X-Studio-Client: 1')
            multipart = (request.mimetype or '').startswith('multipart/form-data')
            if request.method != 'DELETE' and not multipart and request.mimetype != 'application/json':
                raise core.StudioError(415, 'studio.unsupported_media_type', 'Send application/json')

    register_custom_routes(bp)
    app.register_blueprint(bp)

    @app.errorhandler(core.StudioError)
    def studio_error(exc):
        return jsonify(exc.to_dict()), exc.status

    @app.errorhandler(HTTPException)
    def http_error(exc):
        code = {404: 'studio.route_not_found', 405: 'studio.method_not_allowed', 413: 'studio.too_large'}.get(
            exc.code, 'studio.invalid_request')
        allowed = getattr(exc, 'valid_methods', None) if exc.code == 405 else None
        params = {'allowed': sorted(allowed)} if allowed else {}
        return jsonify({'error': {'code': code, 'message': exc.description, 'params': params, 'details': []}}), exc.code

    @app.errorhandler(Exception)
    def internal(exc):
        app.logger.exception('unexpected error')
        return jsonify({'error': {'code': 'studio.internal', 'message': 'Internal error', 'params': {},
                                  'details': []}}), 500

    return app


@pytest.fixture
def dirs(tmp_path, monkeypatch):
    lib = tmp_path / 'studio'
    out = tmp_path / 'outputs'
    lib.mkdir()
    out.mkdir()
    monkeypatch.setenv('EVALSCOPE_STUDIO_DIR', str(lib))
    monkeypatch.setenv('EVALSCOPE_OUTPUT_DIR', str(out))
    return {'lib': str(lib), 'out': str(out)}


@pytest.fixture
def client(dirs):
    app = make_app()
    app.config['TESTING'] = True
    app.config['PROPAGATE_EXCEPTIONS'] = False
    return app.test_client()


@pytest.fixture
def api(client):
    return Api(client)


class Api:
    """JSON helpers with the client header; ``raw`` returns the Flask response."""

    prefix = '/api/v1/studio'

    def __init__(self, client):
        self.client = client

    def get(self, path, **kw):
        return self.client.get(self.prefix + path, **kw)

    def post(self, path, body=None, headers=H, **kw):
        return self.client.post(self.prefix + path, data=json.dumps(body), content_type='application/json',
                                headers=headers, **kw)

    def put(self, path, body=None, headers=H):
        return self.client.put(self.prefix + path, data=json.dumps(body), content_type='application/json',
                               headers=headers)

    def delete(self, path, headers=H):
        return self.client.delete(self.prefix + path, headers=headers)

    def upload(self, files, headers=H):
        """``files`` = [(name, bytes)]."""
        import io
        data = {'file': [(io.BytesIO(content), name) for name, content in files]}
        return self.client.post(self.prefix + '/benchmarks/uploads', data=data, content_type='multipart/form-data',
                                headers=headers)


FAQ_ROWS = [
    {'qid': 'q1', 'prompt': 'What is the capital of France?', 'gold': 'Paris', 'topic': 'geo', 'must': 'Paris'},
    {'qid': 'q2', 'prompt': 'What is 2 + 3?', 'gold': '5', 'topic': 'math', 'must': '5'},
    {'qid': 'q3', 'prompt': 'Which is the largest planet?', 'gold': 'Jupiter', 'topic': 'geo', 'must': 'Jupiter'},
]
FAQ_JSONL = ('\n'.join(json.dumps(r) for r in FAQ_ROWS) + '\n').encode()
QUIZ_CSV = ('id,stem,o1,o2,o3,right\n'
            'm1,What is the boiling point of water in C?,90,100,110,100\n'
            'm2,What is the colour of the sky?,blue,green,red,blue\n'
            'm3,How many legs does a spider have?,4,6,8,6\n').encode()
FAQ_MAPPING = {'input': {'template': '请简要回答：{prompt}'}, 'reference': {'field': 'gold'}, 'id': {'field': 'qid'},
               'subset': {'field': 'topic'}}
QUIZ_MAPPING = {'input': {'field': 'stem'}, 'choices': {'fields': ['o1', 'o2', 'o3']},
                'answer': {'field': 'right', 'format': 'text'}, 'id': {'field': 'id'}}
SCORER_CODE = (
    'def score(sample, prediction, extracted, reference):\n'
    '    hit = str(sample.get("must", "")).lower() in prediction.lower()\n'
    '    exact = str(extracted).strip().lower() == str(reference).strip().lower()\n'
    '    if sample.get("qid") == "q2":\n'
    '        raise ValueError("cannot score q2")\n'
    '    return {"score": 1.0 if exact else 0.0, "reason": f"exact={exact}", "extra": {"contains_any": float(hit)}}\n'
)


def create_benchmark(api, name, kind, files, mapping, scoring=None, prompt=None):
    up = api.upload(files)
    assert up.status_code == 201, up.get_json()
    body = {'name': name, 'display_name': name.upper(), 'description': '', 'kind': kind,
            'upload_id': up.get_json()['upload_id'], 'mapping': mapping,
            'prompt': prompt or {'prompt_template': None, 'system_prompt': None},
            'scoring': scoring or {'extractor_id': None, 'metrics': [], 'scorer': None, 'judge_template_id': None}}
    resp = api.post('/benchmarks', body)
    assert resp.status_code == 201, resp.get_json()
    return resp.get_json()
