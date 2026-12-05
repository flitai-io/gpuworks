"""A pending image job must not be mistaken for a missing template definition."""
import http.server
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import unittest


class BuildStatusTest(unittest.TestCase):
    def test_definition_is_read_only_after_job_ready(self):
        requests = []
        ready = False

        class API(http.server.BaseHTTPRequestHandler):
            def do_GET(self):
                requests.append(self.path)
                if self.path == '/templates/tpl-test/builds/job-test/status':
                    value = {'templateID': 'tpl-test', 'buildID': 'job-test',
                             'status': 'ready' if ready else 'building', 'progress': 100 if ready else 70}
                elif self.path == '/templates/tpl-test' and ready:
                    value = {'templateID': 'tpl-test', 'status': 'READY'}
                else:
                    self.send_error(404)
                    return
                data = json.dumps(value).encode()
                self.send_response(200)
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            def log_message(self, *_):
                pass

        server = http.server.HTTPServer(('127.0.0.1', 0), API)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            binary = os.environ.get('GPUWORKS_TEMPLATE_BUILDER', str(Path(__file__).with_name('template-builder')))
            with tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                state = root / 'receipt.json'
                state.write_text(json.dumps({'phase': 'PENDING', 'template_id': 'tpl-test', 'job_id': 'job-test'}))
                config = root / 'config.json'
                config.write_text(json.dumps({'cube': {'APIURL': 'http://127.0.0.1:' + str(server.server_port), 'APIKey': 'fixture'}}))
                command = [binary, '--config', str(config),
                           '--state', str(state), '--action', 'status']
                subprocess.run(command, check=True, timeout=15, stdout=subprocess.DEVNULL)
                self.assertEqual(json.loads(state.read_text())['phase'], 'building')
                self.assertEqual(requests, ['/templates/tpl-test/builds/job-test/status'])
                ready = True
                subprocess.run(command, check=True, timeout=15, stdout=subprocess.DEVNULL)
                self.assertEqual(json.loads(state.read_text())['phase'], 'READY')
                self.assertEqual(requests[-2:], ['/templates/tpl-test/builds/job-test/status', '/templates/tpl-test'])
        finally:
            server.shutdown()
            server.server_close()
            thread.join(timeout=2)


if __name__ == '__main__':
    unittest.main()
