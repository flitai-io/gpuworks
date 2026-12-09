"""The installer uses the current plugin API and protects existing configuration."""
import contextlib
import http.server
import io
import json
from pathlib import Path
import tempfile
import threading
import unittest
from urllib.parse import parse_qs, urlsplit

from attach import Controller, attach


class AttachTest(unittest.TestCase):
    def test_approval_load_and_resume(self):
        requests = []
        existing = None
        configured = False
        approval = 'sha256:' + 'a' * 64
        identity = {'id': 'acme_hosted_agent', 'version': '0.4.0'}
        manifest = {'plugin_id': identity['id'], 'plugin_version': identity['version']}

        class API(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                requests.append(self.path)
                if self.path == '/api/v1/plugins':
                    self.reply(200, {'items': [existing] if existing else []})
                elif self.path == '/api/v1/x/acme_hosted_agent/config' and existing:
                    self.reply(200, {'setup_required': not configured})
                else:
                    self.reply(404, {})

            def do_POST(self):
                nonlocal existing
                requests.append(self.path)
                path = urlsplit(self.path)
                body = self.rfile.read(int(self.headers['Content-Length']))
                if path.path != '/api/v1/plugins/install' or self.headers['Content-Type'] != 'application/octet-stream' or body != b'fixture':
                    self.reply(400, {})
                elif not path.query:
                    self.reply(409, {'code': 'PLUGIN_APPROVAL_REQUIRED', 'params': dict(identity, approve_hash=approval)})
                elif parse_qs(path.query) == {'approve': [approval], 'enable': ['true']}:
                    existing = identity
                    self.reply(200, {'plugin': identity})
                else:
                    self.reply(409, {})

            def do_PUT(self):
                nonlocal configured
                requests.append(self.path)
                body = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                if self.path == '/api/v1/x/acme_hosted_agent/config' and body == {'node_id': 'test'}:
                    configured = True
                    self.reply(200, {'configured': True})
                else:
                    self.reply(400, {})

            def reply(self, status, value):
                data = json.dumps(value).encode()
                self.send_response(status)
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *args):
                pass

        with http.server.HTTPServer(('127.0.0.1', 0), API) as server:
            thread = threading.Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                with tempfile.TemporaryDirectory() as directory, contextlib.redirect_stdout(io.StringIO()) as output:
                    package = Path(directory) / 'cloud-agent.gwpkg'
                    package.write_bytes(b'fixture')
                    controller = Controller(f'http://127.0.0.1:{server.server_port}')
                    def provision():
                        self.assertEqual(existing, identity)
                        requests.append('provision')
                        return {'node_id': 'test'}

                    self.assertFalse(attach(controller, manifest, package, None, None, provision=provision))
                    self.assertNotIn('provision', requests)
                    with self.assertRaisesRegex(RuntimeError, 'approval digest differs'):
                        attach(controller, manifest, package, None, 'sha256:' + 'b' * 64, provision=provision)
                    self.assertNotIn('provision', requests)
                    self.assertIn(approval, output.getvalue())
                    self.assertIsNone(existing)
                    self.assertTrue(attach(controller, manifest, package, None, approval, provision=provision))
                    self.assertTrue(configured)
                    self.assertTrue(attach(controller, manifest, package, None, approval, provision=provision))
                    self.assertEqual(requests.count('provision'), 1)
                    self.assertEqual(requests.count('/api/v1/x/acme_hosted_agent/config'), 4)
                    existing = dict(identity, version='0.5.0')
                    with self.assertRaisesRegex(RuntimeError, 'different version'):
                        attach(controller, manifest, package, None, approval)
                    self.assertEqual(requests[-1], '/api/v1/plugins')
            finally:
                server.shutdown()
                thread.join()
