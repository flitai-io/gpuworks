"""How requests reach the app: below a base path, from a verified identity, never cross-origin.

On the GPUWorks platform the app is opened through the platform's web entry, either below a path
of the console's own origin (``GPUWORKS_BASE_PATH=/app/<instance>``) or at the root of an entry
port. The entry adds a signed ``X-GPUWorks-Identity`` header to every request it forwards; the
per-instance key is ``GPUWORKS_IDENTITY_SECRET``. Outside the platform both variables are unset:
the app runs at ``/`` and trusts no identity header (anyone who reaches the port may use it).

:class:`EntryMiddleware` wraps the whole WSGI app (the classic service and the studio):

* base path: ``<base>/...`` is served with ``SCRIPT_NAME=<base>``, so every route, redirect and
  page knows the prefix; ``<base>`` alone redirects to ``<base>/``; any other path is 404, except
  the health path, which answers at the root too (the platform probes it without the prefix);
* identity: with a secret, every request except the health check must carry a valid, unexpired
  identity header (401 otherwise); the verified identity is ``environ['evalscope_studio.identity']``;
* cross-origin writes: a POST/PUT/PATCH/DELETE that a browser marks as coming from another origin
  (``Sec-Fetch-Site`` other than ``same-origin``/``none``, or an ``Origin`` whose host is not the
  request's ``Host``) is refused with 403. Requests without either header (curl, scripts) pass.

The identity format is the platform's (its documentation, "Identity header"): ``base64url(JSON)``
``.`` ``base64url(HMAC-SHA256(secret, first part))``, both unpadded, the secret's string used as
the key as given, valid until its ``exp`` (unix seconds). The payload names a subject: without
``sub`` a signed-in account (``uid``, ``usr``, ``role``), with ``sub: app`` another app instance
calling through the platform (``app``, ``ins_from``) and no account. Keys this verifier does not
know are ignored; a ``sub`` it does not know is refused.
"""

import base64
import binascii
import hashlib
import hmac
import json
import re
import time
from dataclasses import dataclass
from typing import Callable, Iterable, Optional
from urllib.parse import urlsplit

IDENTITY_HEADER = 'X-GPUWorks-Identity'
ENV_BASE_PATH = 'GPUWORKS_BASE_PATH'
ENV_IDENTITY_SECRET = 'GPUWORKS_IDENTITY_SECRET'
HEALTH_PATH = '/health'
IDENTITY_ENVIRON_KEY = 'evalscope_studio.identity'

UNSAFE_METHODS = frozenset(('POST', 'PUT', 'PATCH', 'DELETE'))
_SEGMENT = re.compile(r'^[A-Za-z0-9._~-]+$')
_B64URL = re.compile(r'^[A-Za-z0-9_-]*$')


class IdentityError(Exception):
    """Why an identity header was refused; ``code`` is stable."""

    def __init__(self, code: str, message: str):
        super().__init__(message)
        self.code = code
        self.message = message


NO_SECRET = 'identity.no_secret'
MISSING = 'identity.missing'
INVALID = 'identity.invalid'
EXPIRED = 'identity.expired'


SUBJECT_APP = 'app'


@dataclass(frozen=True)
class Identity:
    uid: int
    usr: str
    role: str
    ins: str
    iat: int
    exp: int
    sub: str = ''
    app: str = ''
    ins_from: str = ''

    @property
    def is_app(self) -> bool:
        """Another app instance is calling (no account)."""
        return self.sub == SUBJECT_APP


def normalize_base_path(value: Optional[str]) -> str:
    """``GPUWORKS_BASE_PATH`` as the prefix routes are mounted below: ``''`` for the root, else
    ``/a/b`` (no trailing slash). Raises ``ValueError`` for anything but plain path segments."""
    raw = (value or '').strip()
    if raw in ('', '/'):
        return ''
    if not raw.startswith('/'):
        raise ValueError(f'base path {raw!r}: want an absolute path such as /app/evalscope')
    segments = raw.strip('/').split('/')
    for seg in segments:
        if not _SEGMENT.match(seg) or seg in ('.', '..'):
            raise ValueError(f'base path {raw!r}: want plain path segments ([A-Za-z0-9._~-], no . or ..)')
    return '/' + '/'.join(segments)


def _b64url_decode(text: str) -> bytes:
    if not _B64URL.match(text) or len(text) % 4 == 1:
        raise ValueError('not unpadded base64url')
    return base64.urlsafe_b64decode(text + '=' * (-len(text) % 4))


def verify_identity(value: Optional[str], secret: Optional[str], now: Optional[float] = None) -> Identity:
    """Check an identity header value against *secret* at *now*; raises :class:`IdentityError`."""
    if not secret:
        raise IdentityError(NO_SECRET, 'no identity secret: not running on the platform')
    if not value:
        raise IdentityError(MISSING, 'the request has no identity header')
    payload, sep, sig = value.partition('.')
    if not sep:
        raise IdentityError(INVALID, 'identity header is malformed or its signature does not match')
    expected = hmac.new(secret.encode(), payload.encode('ascii', 'replace'), hashlib.sha256).digest()
    try:
        got = _b64url_decode(sig)
    except (ValueError, binascii.Error):
        got = b''
    if not hmac.compare_digest(got, expected):
        raise IdentityError(INVALID, 'identity header is malformed or its signature does not match')
    try:
        data = json.loads(_b64url_decode(payload))
        sub = str(data.get('sub', ''))
        if sub == SUBJECT_APP:
            identity = Identity(uid=0, usr='', role='', ins=str(data['ins']), iat=int(data['iat']),
                                exp=int(data['exp']), sub=sub, app=str(data['app']), ins_from=str(data['ins_from']))
        elif sub == '':
            identity = Identity(uid=int(data['uid']), usr=str(data['usr']), role=str(data['role']),
                                ins=str(data['ins']), iat=int(data['iat']), exp=int(data['exp']))
        else:
            raise ValueError(f'unknown subject {sub!r}')
    except (ValueError, binascii.Error, KeyError, TypeError, AttributeError):
        raise IdentityError(INVALID, 'identity header is malformed or its signature does not match') from None
    if (time.time() if now is None else now) >= identity.exp:
        raise IdentityError(EXPIRED, 'identity header has expired')
    return identity


def _json_error(start_response, status: str, code: str, message: str) -> Iterable[bytes]:
    body = json.dumps({'error': {'code': code, 'message': message, 'params': {}, 'details': []}}).encode()
    start_response(status, [('Content-Type', 'application/json'), ('Content-Length', str(len(body))),
                            ('Cache-Control', 'no-store'), ('X-Content-Type-Options', 'nosniff')])
    return [body]


def cross_origin_write(environ: dict) -> bool:
    """A state-changing request a browser sent from another origin (including same-site ones)."""
    if environ.get('REQUEST_METHOD', 'GET').upper() not in UNSAFE_METHODS:
        return False
    fetch_site = (environ.get('HTTP_SEC_FETCH_SITE') or '').strip().lower()
    if fetch_site:
        return fetch_site not in ('same-origin', 'none')
    origin = (environ.get('HTTP_ORIGIN') or '').strip()
    if not origin:
        return False
    if origin == 'null':
        return True
    host = (environ.get('HTTP_HOST') or '').strip().lower()
    return urlsplit(origin).netloc.lower() != host


class EntryMiddleware:
    """WSGI wrapper applying the base path, the identity check and the cross-origin write check."""

    def __init__(self, app: Callable, base_path: str = '', identity_secret: str = '',
                 health_path: str = HEALTH_PATH, clock: Callable[[], float] = time.time):
        self.app = app
        self.base = normalize_base_path(base_path)
        self.secret = identity_secret or ''
        self.health_path = health_path
        self.clock = clock

    def __call__(self, environ, start_response):
        path = environ.get('PATH_INFO') or '/'
        base = self.base
        if base:
            if path == base:
                query = environ.get('QUERY_STRING') or ''
                location = base + '/' + (f'?{query}' if query else '')
                start_response('308 Permanent Redirect', [('Location', location), ('Content-Length', '0')])
                return [b'']
            if path.startswith(base + '/'):
                environ['SCRIPT_NAME'] = (environ.get('SCRIPT_NAME') or '') + base
                environ['PATH_INFO'] = path[len(base):]
            elif path != self.health_path:
                return _json_error(start_response, '404 Not Found', 'entry.outside_base_path',
                                   f'This app is served below {base}/')
        inner = environ.get('PATH_INFO') or '/'
        if inner == self.health_path and environ.get('REQUEST_METHOD', 'GET').upper() in ('GET', 'HEAD'):
            return self.app(environ, start_response)
        if self.secret:
            try:
                environ[IDENTITY_ENVIRON_KEY] = verify_identity(environ.get('HTTP_X_GPUWORKS_IDENTITY'), self.secret,
                                                                self.clock())
            except IdentityError as exc:
                return _json_error(start_response, '401 Unauthorized', exc.code, exc.message)
        if cross_origin_write(environ):
            return _json_error(start_response, '403 Forbidden', 'entry.cross_origin',
                               'Cross-origin requests may not change anything')
        return self.app(environ, start_response)
