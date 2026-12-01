"""Helpers for the studio tests (importable from tests and from spawn children)."""

WRITE = {'X-Studio-Client': '1'}


def error_of(response):
    """The ``error`` object of an error response, after checking the exact envelope keys."""
    body = response.get_json()
    assert set(body) == {'error'}, body
    assert set(body['error']) == {'code', 'message', 'params', 'details'}, body
    return body['error']


def post(client, path, json=None, **kwargs):
    return client.post(path, json=json, headers=WRITE, **kwargs)


def put(client, path, json=None, **kwargs):
    return client.put(path, json=json, headers=WRITE, **kwargs)


def delete(client, path, **kwargs):
    return client.delete(path, headers=WRITE, **kwargs)
