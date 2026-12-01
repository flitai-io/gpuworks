"""A small forward proxy for tests: absolute-form HTTP requests and CONNECT tunnels, every request recorded.

Behaves like squid/tinyproxy on the paths clients use: ``GET http://host:port/path`` is forwarded
(hop-by-hop and ``Proxy-*`` headers dropped), ``CONNECT host:port`` opens a raw tunnel. With
``credentials=("user", "pass")`` a request without the matching ``Proxy-Authorization: Basic`` gets
407 with ``Proxy-Authenticate``, as real proxies answer. ``requests`` records ``{"method", "target",
"proxy_authorization"}`` so tests can assert which requests went through the proxy and with which
credentials.
"""

import base64
import http.client
import select
import socket
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Dict, List, Optional, Tuple
from urllib.parse import urlsplit

HOP_BY_HOP = {'connection', 'keep-alive', 'proxy-authorization', 'proxy-authenticate', 'proxy-connection', 'te',
              'trailers', 'transfer-encoding', 'upgrade'}


class ProxyStub:
    def __init__(self, credentials: Optional[Tuple[str, str]] = None):
        self.credentials = credentials
        self.requests: List[Dict] = []
        self._lock = threading.Lock()
        self.server = ThreadingHTTPServer(('127.0.0.1', 0), self._handler())
        self.server.daemon_threads = True
        self.port = self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def url(self, user: Optional[str] = None, password: Optional[str] = None) -> str:
        auth = f'{user}:{password}@' if user else ''
        return f'http://{auth}127.0.0.1:{self.port}'

    def close(self):
        self.server.shutdown()
        self.server.server_close()

    def targets(self) -> List[str]:
        with self._lock:
            return [r['target'] for r in self.requests]

    def _handler(self):
        stub = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = 'HTTP/1.1'

            def log_message(self, *args):
                pass

            def _authorized(self) -> bool:
                header = self.headers.get('Proxy-Authorization')
                with stub._lock:
                    stub.requests.append({'method': self.command, 'target': self.path, 'proxy_authorization': header})
                if stub.credentials is None:
                    return True
                expected = 'Basic ' + base64.b64encode(':'.join(stub.credentials).encode()).decode()
                if header == expected:
                    return True
                self.send_response(407)
                self.send_header('Proxy-Authenticate', 'Basic realm="stub"')
                self.send_header('Content-Length', '0')
                self.end_headers()
                return False

            def do_CONNECT(self):
                if not self._authorized():
                    return
                host, _, port = self.path.rpartition(':')
                try:
                    upstream = socket.create_connection((host, int(port)), timeout=10)
                except OSError:
                    self.send_error(502)
                    return
                self.send_response(200, 'Connection established')
                self.end_headers()
                sockets = [self.connection, upstream]
                try:
                    while True:
                        ready, _, _ = select.select(sockets, [], [], 10)
                        if not ready:
                            break
                        for s in ready:
                            data = s.recv(65536)
                            if not data:
                                return
                            (upstream if s is self.connection else self.connection).sendall(data)
                finally:
                    upstream.close()
                    self.close_connection = True

            def _forward(self):
                if not self._authorized():
                    return
                target = urlsplit(self.path)
                length = int(self.headers.get('Content-Length') or 0)
                body = self.rfile.read(length) if length else None
                headers = {k: v for k, v in self.headers.items() if k.lower() not in HOP_BY_HOP}
                conn = http.client.HTTPConnection(target.hostname, target.port or 80, timeout=30)
                path = target.path + (f'?{target.query}' if target.query else '')
                try:
                    conn.request(self.command, path or '/', body=body, headers=headers)
                    resp = conn.getresponse()
                    data = resp.read()
                except OSError:
                    self.send_error(502)
                    return
                finally:
                    conn.close()
                self.send_response(resp.status)
                for k, v in resp.getheaders():
                    if k.lower() not in HOP_BY_HOP and k.lower() != 'content-length':
                        self.send_header(k, v)
                self.send_header('Content-Length', str(len(data)))
                self.end_headers()
                self.wfile.write(data)

            do_GET = do_POST = do_PUT = do_DELETE = _forward

        return Handler
