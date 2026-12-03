"""Exercise actual child-process readiness, failure and signal cleanup on Linux."""
import json
import os
from pathlib import Path
import queue
import signal
import subprocess
import sys
import tempfile
import threading
import time
import unittest

from configuration import allocate_ports


CHILD = '''
import http.server,subprocess,sys
worker=subprocess.Popen([sys.executable,'-c','import time; time.sleep(120)'])
print('worker_pid='+str(worker.pid),flush=True)
class Handler(http.server.BaseHTTPRequestHandler):
 def log_message(self,*args):pass
 def do_GET(self):
  self.send_response(200);self.end_headers();self.wfile.write(b'ok')
http.server.HTTPServer(('127.0.0.1',int(sys.argv[1])),Handler).serve_forever()
'''


@unittest.skipUnless(sys.platform.startswith('linux'), 'Process-group checks read Linux /proc')
class SupervisorTests(unittest.TestCase):
    def execute(self, fail_role=None):
        with tempfile.TemporaryDirectory() as directory:
            child = Path(directory) / 'child.py'
            child.write_text(CHILD)
            commands = {}
            for role, port in zip(['prefill', 'decode', 'router'], allocate_ports([1, 1, 1], set())):
                commands[role] = {'argv': [sys.executable, '-u', str(child), str(port)],
                                  'env': dict(os.environ), 'url': f'http://127.0.0.1:{port}'}
            source = 'from supervisor import Supervisor\ns=Supervisor(' + repr(commands) + ')\nraise SystemExit(s.run(15))'
            process = subprocess.Popen([sys.executable, '-u', '-c', source], stdout=subprocess.PIPE,
                                       stderr=subprocess.STDOUT, text=True)
            pids, workers, output = {}, [], []
            lines = queue.Queue()

            def read_output():
                with process.stdout:
                    for line in process.stdout:
                        output.append(line)
                        lines.put(line)
            reader = threading.Thread(target=read_output, daemon=True)
            reader.start()
            ready = False
            try:
                deadline = time.monotonic() + 20
                while time.monotonic() < deadline:
                    try:
                        line = lines.get(timeout=1)
                    except queue.Empty:
                        self.assertIsNone(process.poll(), ''.join(output))
                        continue
                    if 'worker_pid=' in line:
                        workers.append(int(line.split('worker_pid=')[1]))
                    if line.startswith('{'):
                        event = json.loads(line)
                        if event.get('event') == 'role_started':
                            pids[event['role']] = event['pid']
                        if event.get('event') == 'ready':
                            ready = True
                            break
                self.assertTrue(ready, ''.join(output))
                if fail_role:
                    os.kill(pids[fail_role], signal.SIGKILL)
                else:
                    process.send_signal(signal.SIGTERM)
                process.wait(timeout=20)
                reader.join(timeout=5)
                self.assertEqual(process.returncode == 0, fail_role is None, ''.join(output))
                for pid in [*pids.values(), *workers]:
                    path = Path(f'/proc/{pid}/stat')
                    self.assertTrue(not path.exists() or path.read_text().split()[2] == 'Z', f'worker still running: {pid}')
            finally:
                if process.poll() is None:
                    process.terminate()
                    process.wait(timeout=15)

    def test_sigterm_stops_all_workers(self):
        self.execute()

    def test_each_failed_service_stops_the_other_groups(self):
        for role in ['prefill', 'decode', 'router']:
            with self.subTest(role=role):
                self.execute(role)


if __name__ == '__main__':
    unittest.main()
