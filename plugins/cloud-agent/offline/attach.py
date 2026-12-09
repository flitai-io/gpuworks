#!/usr/bin/env python3
"""Install a verified bundled .gwpkg and attach its prepared Cube node."""
import argparse
from contextlib import contextmanager
import getpass
import http.cookiejar
import json
from pathlib import Path
import re
import time
import urllib.error
import urllib.parse
import urllib.request

from common import PLUGIN_PACKAGE, has_plugin_package, verify


APPROVAL = re.compile(r'sha256:[0-9a-f]{64}')


class APIError(RuntimeError):
    def __init__(self, method, path, status, payload):
        super().__init__(f'GPUWorks {method} {path.split("?")[0]}: HTTP {status}')
        self.status = status
        self.payload = payload


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


class Controller:
    def __init__(self, origin):
        self.origin = origin
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}),
            urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()), NoRedirect())

    def request(self, path, method='GET', value=None, package=None):
        headers = {'Content-Type': 'application/json', 'Origin': self.origin}
        if package is not None:
            with package.open('rb') as stream:
                headers.update({'Content-Type': 'application/octet-stream',
                                'Content-Length': str(package.stat().st_size)})
                return self.send(path, method, headers, stream)
        return self.send(path, method, headers, json.dumps(value).encode() if value is not None else None)

    def send(self, path, method, headers, data):
        request = urllib.request.Request(self.origin + '/api/v1' + path,
                                         data=data, method=method, headers=headers)
        try:
            with self.opener.open(request, timeout=120) as response:
                return read_json(response)
        except urllib.error.HTTPError as error:
            with error:
                try:
                    payload = read_json(error)
                except (ValueError, RuntimeError):
                    payload = None
                raise APIError(method, path, error.code, payload) from None


def read_json(response):
    raw = response.read((1 << 20) + 1)
    if len(raw) > 1 << 20:
        raise RuntimeError('controller response exceeds 1 MiB')
    return json.loads(raw) if raw else None


def attach(controller, manifest, package, config, approve, *, readiness_timeout=45, provision=None):
    plugin_id, version = manifest['plugin_id'], manifest['plugin_version']
    api = controller.request
    items = api('/plugins')['items']
    current = next((item for item in items if item['id'] == plugin_id), None)
    if current and current['version'] != version:
        raise RuntimeError('a different version is installed; use the plugin upgrade procedure')

    path = '/plugins/install'
    try:
        api(path, 'POST', package=package)
    except APIError as error:
        payload = error.payload
        if error.status != 409 or not isinstance(payload, dict) or payload.get('code') != 'PLUGIN_APPROVAL_REQUIRED':
            raise
        params = payload['params']
        if (params.get('id') != plugin_id or params.get('version') != version or
                not APPROVAL.fullmatch(params.get('approve_hash', ''))):
            raise RuntimeError('bundle metadata does not match the verified package') from None
    else:
        raise RuntimeError('controller did not require package approval')
    expected = params['approve_hash']
    if approve is None:
        print(f"Permissions: {params.get('permissions', '')}")
        print(f"Rerun with --approve {expected} to install {plugin_id} {version}.")
        return False
    if approve != expected:
        raise RuntimeError('approval digest differs from the verified package')
    installed = api(path + '?' + urllib.parse.urlencode({'approve': approve, 'enable': 'true'}),
                    'POST', package=package)['plugin']
    if installed['id'] != plugin_id or installed['version'] != version:
        raise RuntimeError('bundle metadata does not match the installed package')
    base = '/x/' + plugin_id
    stop = time.monotonic() + readiness_timeout
    while True:
        try:
            state = api(base + '/config')
            break
        except APIError as error:
            if error.status != 503 or time.monotonic() >= stop:
                raise
            time.sleep(0.25)
    if state['setup_required'] and provision is not None:
        config = provision()
    if state['setup_required'] and config is not None:
        api(base + '/config', 'PUT', config)
        if api(base + '/config')['setup_required']:
            raise RuntimeError('plugin configuration was not activated')
    print(f'Plugin loaded: {plugin_id} {version}')
    if config is None and state['setup_required']:
        print('CubeSandbox setup is pending.')
    return True


@contextmanager
def admin_session(url, username, password_file):
    url = url.rstrip('/')
    parsed = urllib.parse.urlsplit(url)
    if parsed.scheme not in ('http', 'https') or not parsed.hostname or parsed.path or parsed.username is not None or parsed.query or parsed.fragment:
        raise RuntimeError('controller must be an HTTP(S) origin without path or credentials')
    password = password_file.read_text().strip() if password_file else getpass.getpass('GPUWorks admin password: ')
    controller = Controller(url)
    controller.request('/auth/login', 'POST', {'username': username, 'password': password})
    try:
        yield controller
    finally:
        controller.request('/auth/logout', 'POST')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--gpuworks', required=True, help='GPUWorks controller origin')
    parser.add_argument('--config', type=Path, help='private plugin-config.json from install.py')
    parser.add_argument('--username', default='admin')
    parser.add_argument('--password-file', type=Path)
    parser.add_argument('--approve', help='approval digest from the first invocation')
    args = parser.parse_args()

    root = Path(__file__).resolve().parent
    manifest = verify(root)
    if not has_plugin_package(manifest):
        parser.error('bundle must contain a signed plugin/cloud-agent.gwpkg and its plugin ID and version')
    if args.approve is not None and not APPROVAL.fullmatch(args.approve):
        parser.error('invalid package approval digest')
    config = json.loads(args.config.read_text()) if args.config else None
    try:
        with admin_session(args.gpuworks, args.username, args.password_file) as controller:
            attach(controller, manifest, root / PLUGIN_PACKAGE, config, args.approve)
    except (RuntimeError, urllib.error.URLError) as error:
        parser.exit(1, str(error) + '\n')


if __name__ == '__main__':
    main()
