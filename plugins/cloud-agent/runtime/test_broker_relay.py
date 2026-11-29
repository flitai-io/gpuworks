"""Real pipe/socket tests for large requests, half-close and server-first close."""
import hashlib
from pathlib import Path
import socket
import subprocess
import sys
import threading
import unittest


class RelayTest(unittest.TestCase):
    def test_large_request_half_close_and_response(self):
        body = bytes(range(256)) * 4096
        with socket.socket() as listener:
            listener.bind(('127.0.0.1', 0))
            listener.listen(1)
            listener.settimeout(5)

            def serve():
                with listener.accept()[0] as client:
                    client.settimeout(5)
                    h = hashlib.sha256()
                    while block := client.recv(32768):
                        h.update(block)
                    client.sendall(h.hexdigest().encode() + b'\n' + body)

            thread = threading.Thread(target=serve)
            thread.start()
            result = subprocess.run([sys.executable, str(Path(__file__).with_name('broker_relay.py')),
                '--port', str(listener.getsockname()[1])], input=body, capture_output=True, timeout=10)
            thread.join(5)
            self.assertFalse(thread.is_alive())
            self.assertEqual(result.returncode, 0, result.stderr.decode())
            expected = hashlib.sha256(body).hexdigest().encode() + b'\n' + body
            self.assertEqual(hashlib.sha256(result.stdout).hexdigest(), hashlib.sha256(expected).hexdigest())

    def test_server_close_does_not_wait_for_stdin_eof(self):
        with socket.socket() as listener:
            listener.bind(('127.0.0.1', 0))
            listener.listen(1)
            listener.settimeout(5)
            process = subprocess.Popen([sys.executable, str(Path(__file__).with_name('broker_relay.py')),
                '--port', str(listener.getsockname()[1])], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                stderr=subprocess.PIPE)
            try:
                with listener.accept()[0] as client:
                    client.sendall(b'response without client EOF')
                self.assertEqual(process.wait(timeout=5), 0)
                self.assertEqual(process.stdout.read(128), b'response without client EOF')
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=5)
                process.stdin.close()
                process.stdout.close()
                process.stderr.close()


if __name__ == '__main__':
    unittest.main()
