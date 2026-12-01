"""Per-endpoint proxy (api.md §2.1): which proxy, if any, requests to an external endpoint go through.

An endpoint's ``proxy`` setting is one of

* ``node`` (default): what the container's environment says — the platform injects the node's
  ``HTTP(S)_PROXY`` / ``NO_PROXY`` (both spellings) into app containers; lowercase wins when both
  are set, as in ``urllib``/``requests``/``httpx``;
* ``custom``: a proxy URL of its own (``http``, ``https``, and ``socks5``/``socks5h`` when the
  image has the SOCKS libraries), the environment ignored;
* ``direct``: no proxy, the environment ignored.

``no_proxy`` (comma separated, the ``NO_PROXY`` syntax: host, ``.domain``/``*.domain``, ``host:port``,
IP or CIDR, ``*``) is added to the environment's list in ``node`` mode and is the whole list in
``custom`` mode. The platform gateway is always reached directly.

A proxy URL's credentials are a secret like an API key: the endpoint document keeps the URL without
them, the full URL lives only in ``secrets/<ep_id>.proxy.json`` (0600), and every view masks them.

:func:`route_for` is the single decision used everywhere: connectivity tests and model lists
(``requests`` sessions built by :func:`requests_kwargs`), the judge try-out (``httpx`` keyword
arguments from :func:`httpx_kwargs`) and the evaluation subprocess, where :func:`install_routes`
mounts one transport per endpoint origin on every ``httpx`` client — EvalScope's OpenAI-compatible
model and judge build their ``openai.OpenAI``/``AsyncOpenAI`` clients without a way to pass one in,
and the OpenAI SDK's clients are ``httpx`` clients.
"""

import ipaddress
import os
from typing import Any, Dict, List, Optional, Tuple
from urllib.parse import urlsplit, urlunsplit

from .errors import StudioError, detail
from .store import atomic_write_json, ensure_dir, read_json, safe_join

MODES = ('node', 'custom', 'direct')
SCHEMES = ('http', 'https', 'socks5', 'socks5h')
SOCKS_SCHEMES = ('socks5', 'socks5h')
MASK = '***'


# ---------------------------------------------------------------------------
# URLs
# ---------------------------------------------------------------------------


def mask(url: Optional[str]) -> Optional[str]:
    """*url* with its user name and password replaced by ``***`` (None stays None)."""
    if not url:
        return None
    try:
        parts = urlsplit(url)
    except ValueError:
        return MASK
    if '@' not in parts.netloc:
        return url
    userinfo, _, hostport = parts.netloc.rpartition('@')
    masked = MASK + (':' + MASK if ':' in userinfo else '')
    return urlunsplit((parts.scheme, f'{masked}@{hostport}', parts.path, parts.query, parts.fragment))


def strip_credentials(url: str) -> str:
    parts = urlsplit(url)
    hostport = parts.netloc.rpartition('@')[2]
    return urlunsplit((parts.scheme, hostport, parts.path, parts.query, parts.fragment))


def has_credentials(url: Optional[str]) -> bool:
    return bool(url) and '@' in urlsplit(url).netloc


def socks_available() -> bool:
    """SOCKS needs PySocks (``requests``) and socksio (``httpx``)."""
    try:
        import socks  # noqa: F401
        import socksio  # noqa: F401
    except ImportError:
        return False
    return True


def check_proxy_url(raw: str) -> str:
    """A normalized proxy URL (``scheme://[user[:pass]@]host[:port]``) or a 400."""
    url = (raw or '').strip()

    def invalid(why: str):
        return StudioError(400, 'studio.invalid_request', f'Invalid proxy URL: {why}',
                           details=[detail('proxy.url', why)])

    try:
        parts = urlsplit(url)
        parts.port  # raises on a bad port
    except ValueError:
        raise invalid('not a URL with a valid port') from None
    scheme = parts.scheme.lower()
    if scheme not in SCHEMES:
        raise invalid('expected http://, https://, socks5:// or socks5h://')
    if not parts.hostname:
        raise invalid('missing host')
    if parts.path not in ('', '/') or parts.query or parts.fragment:
        raise invalid('a proxy URL has no path, query or fragment')
    if any(c.isspace() or ord(c) < 32 for c in url):
        raise invalid('contains whitespace or control characters')
    if MASK in parts.netloc.rpartition('@')[0]:
        raise invalid('the credentials are the masked ones; omit url to keep the saved proxy')
    if scheme in SOCKS_SCHEMES and not socks_available():
        raise StudioError(400, 'endpoint.proxy_unsupported',
                          f'{scheme}:// proxies need the SOCKS libraries, which this image does not have',
                          {'scheme': scheme})
    return urlunsplit((scheme, parts.netloc, '', '', ''))


def normalize_no_proxy(raw: Optional[str]) -> str:
    entries = [e.strip() for e in (raw or '').replace(';', ',').split(',')]
    out: List[str] = []
    for entry in entries:
        if not entry:
            continue
        if any(c.isspace() for c in entry) or '/' in entry and not _is_cidr(entry):
            raise StudioError(400, 'studio.invalid_request', f'Invalid NO_PROXY entry {entry!r}',
                              details=[detail('proxy.no_proxy', 'host, .domain, host:port, IP, CIDR or *')])
        if entry not in out:
            out.append(entry)
    return ','.join(out)


def _is_cidr(entry: str) -> bool:
    try:
        ipaddress.ip_network(entry, strict=False)
    except ValueError:
        return False
    return True


def bypasses(url: str, no_proxy: str) -> bool:
    """Whether *url*'s host matches the ``NO_PROXY``-style list *no_proxy*."""
    try:
        parts = urlsplit(url)
        host = (parts.hostname or '').lower()
        port = parts.port or {'http': 80, 'https': 443}.get(parts.scheme)
    except ValueError:
        return False
    for raw in (no_proxy or '').split(','):
        entry = raw.strip().lower()
        if not entry:
            continue
        if entry == '*':
            return True
        if '/' in entry:
            try:
                if ipaddress.ip_address(host) in ipaddress.ip_network(entry, strict=False):
                    return True
            except ValueError:
                pass
            continue
        entry_port = None
        if entry.startswith('['):  # [::1]:8080
            bracket = entry.find(']')
            entry, rest = entry[1:bracket], entry[bracket + 1:]
            entry_port = rest[1:] if rest.startswith(':') else None
        elif entry.count(':') == 1:
            entry, entry_port = entry.split(':')
        if entry_port is not None and entry_port != str(port):
            continue
        entry = entry.lstrip('*')
        if entry.startswith('.'):
            if host.endswith(entry) or host == entry[1:]:
                return True
        elif host == entry or host.endswith('.' + entry):
            return True
    return False


# ---------------------------------------------------------------------------
# the environment (node mode)
# ---------------------------------------------------------------------------


def _env(name: str) -> Tuple[Optional[str], Optional[str]]:
    """``(value, variable)`` of *name* in either spelling, lowercase first; empty values do not count."""
    for var in (name.lower(), name.upper()):
        value = os.environ.get(var)
        if value and value.strip():
            return value.strip(), var
    return None, None


def env_proxy(scheme: str) -> Tuple[Optional[str], Optional[str]]:
    """The environment's proxy for a target *scheme* and the variable it came from."""
    value, var = _env(f'{scheme}_proxy')
    if value is None:
        value, var = _env('all_proxy')
    return value, var


def node_proxy() -> Dict[str, Any]:
    """``/info.node_proxy``: the container's proxy variables, credentials masked."""
    out: Dict[str, Any] = {}
    for key in ('http', 'https', 'all'):
        value, var = _env(f'{key}_proxy')
        out[key] = {'url': mask(value), 'env_var': var} if value else None
    value, var = _env('no_proxy')
    out['no_proxy'] = value or ''
    out['no_proxy_env_var'] = var
    return out


# ---------------------------------------------------------------------------
# settings and routes
# ---------------------------------------------------------------------------


class Route:
    """Where requests to one endpoint go: ``proxy`` (full URL, credentials included, or None = direct)
    and the public ``view`` (api.md ``ProxyRoute``)."""

    def __init__(self, proxy: Optional[str], reason: str, env_var: Optional[str] = None):
        self.proxy = proxy
        self.reason = reason  # custom | node | node_unset | direct | no_proxy | platform
        self.env_var = env_var

    def view(self) -> Dict[str, Any]:
        return {'proxy': mask(self.proxy), 'reason': self.reason, 'env_var': self.env_var}

    def __repr__(self) -> str:  # never the credentials
        return f'Route({mask(self.proxy)!r}, {self.reason!r})'


PLATFORM = Route(None, 'platform')


def setting_of(doc: Optional[Dict[str, Any]]) -> Dict[str, Any]:
    """The stored setting of an endpoint document; documents from before proxies were added are ``node``."""
    stored = (doc or {}).get('proxy') or {}
    mode = stored.get('mode') if stored.get('mode') in MODES else 'node'
    return {'mode': mode, 'url': stored.get('url') if mode == 'custom' else None,
            'no_proxy': stored.get('no_proxy') or ''}


def route_for(url: str, setting: Dict[str, Any], proxy_url: Optional[str] = None) -> Route:
    """The route of requests to *url* under *setting*; *proxy_url* is the custom URL with its credentials."""
    mode = setting.get('mode') or 'node'
    extra = setting.get('no_proxy') or ''
    if mode == 'direct':
        return Route(None, 'direct')
    if mode == 'custom':
        if bypasses(url, extra):
            return Route(None, 'no_proxy')
        return Route(proxy_url or setting.get('url'), 'custom')
    scheme = urlsplit(url).scheme.lower() or 'http'
    env_no_proxy, _ = _env('no_proxy')
    if bypasses(url, ','.join(x for x in (env_no_proxy, extra) if x)):
        return Route(None, 'no_proxy')
    proxy, var = env_proxy(scheme)
    if proxy is None:
        return Route(None, 'node_unset')
    return Route(proxy, 'node', var)


def public_setting(setting: Dict[str, Any], has_secret: bool) -> Dict[str, Any]:
    url = setting.get('url')
    if url and has_secret:
        parts = urlsplit(url)
        url = urlunsplit((parts.scheme, f'{MASK}:{MASK}@{parts.netloc}', parts.path, '', ''))
    return {'mode': setting['mode'], 'url': url, 'has_credentials': bool(has_secret),
            'no_proxy': setting.get('no_proxy') or ''}


class ProxySecrets:
    """``<library>/secrets/<ep_id>.proxy.json`` = ``{"proxy_url": "<url with credentials>"}`` (0600)."""

    def __init__(self, directory: str):
        self.directory = os.path.abspath(directory)

    def _path(self, endpoint_id: str) -> str:
        return safe_join(self.directory, f'{endpoint_id}.proxy.json')

    def get(self, endpoint_id: str) -> Optional[str]:
        value = (read_json(self._path(endpoint_id)) or {}).get('proxy_url')
        return value if isinstance(value, str) and value else None

    def put(self, endpoint_id: str, proxy_url: str) -> None:
        ensure_dir(self.directory, mode=0o700)
        atomic_write_json(self._path(endpoint_id), {'proxy_url': proxy_url}, mode=0o600)

    def delete(self, endpoint_id: str) -> None:
        try:
            os.unlink(self._path(endpoint_id))
        except FileNotFoundError:
            pass


def secrets_of(lib) -> ProxySecrets:
    return ProxySecrets(lib.secrets.directory)


def check_setting(req: Optional[Dict[str, Any]], previous: Optional[Dict[str, Any]],
                  previous_secret: Optional[str]) -> Tuple[Dict[str, Any], Optional[str], bool]:
    """Validate a request's ``proxy`` against what was stored.

    Returns ``(stored setting, full custom URL or None, keep_previous_secret)``. ``url`` omitted in
    ``custom`` mode keeps the stored URL (and its credentials); a URL replaces both.
    """
    req = dict(req or {})
    mode = req.get('mode') or 'node'
    no_proxy = normalize_no_proxy(req.get('no_proxy'))
    url = req.get('url')
    if mode != 'custom':
        if url:
            raise StudioError(400, 'studio.invalid_request', f'proxy.mode={mode} does not take a url',
                              details=[detail('proxy.url', 'only for mode custom')])
        return {'mode': mode, 'url': None, 'no_proxy': no_proxy}, None, False
    if not url:
        prev = setting_of(previous) if previous is not None else None
        if not prev or prev['mode'] != 'custom' or not prev['url']:
            raise StudioError(400, 'studio.invalid_request', 'proxy.url is required for mode custom',
                              details=[detail('proxy.url', 'required for mode custom')])
        return {'mode': 'custom', 'url': prev['url'], 'no_proxy': no_proxy}, previous_secret or prev['url'], True
    full = check_proxy_url(url)
    return {'mode': 'custom', 'url': strip_credentials(full), 'no_proxy': no_proxy}, full, False


def save_secret(lib, endpoint_id: str, setting: Dict[str, Any], full_url: Optional[str]) -> None:
    store = secrets_of(lib)
    if setting['mode'] == 'custom' and has_credentials(full_url):
        store.put(endpoint_id, full_url)
    else:
        store.delete(endpoint_id)


def endpoint_route(lib, doc: Dict[str, Any]) -> Route:
    setting = setting_of(doc)
    return route_for(doc['base_url'], setting, secrets_of(lib).get(doc['id']) if setting['mode'] == 'custom' else None)


# ---------------------------------------------------------------------------
# clients
# ---------------------------------------------------------------------------


def requests_kwargs(route: Optional[Route]) -> Dict[str, Any]:
    """``proxies`` for a ``requests`` session with ``trust_env=False`` ({} = direct)."""
    if route is None or route.proxy is None:
        return {'proxies': {}}
    return {'proxies': {'http': route.proxy, 'https': route.proxy}}


def httpx_kwargs(route: Optional[Route]) -> Dict[str, Any]:
    """Keyword arguments for ``httpx.request``/``httpx.Client`` that follow *route* (env ignored)."""
    if route is None:
        return {}
    return {'proxy': route.proxy, 'trust_env': False}


def origin_pattern(url: str) -> str:
    """The ``httpx`` mount pattern of *url*'s scheme, host and (non-default) port."""
    parts = urlsplit(url)
    host = parts.hostname or ''
    if ':' in host:
        host = f'[{host}]'
    port = parts.port
    default = {'http': 80, 'https': 443}.get(parts.scheme)
    return f'{parts.scheme}://{host}' + (f':{port}' if port and port != default else '')


def child_routes(pairs) -> Dict[str, Optional[str]]:
    """``{origin pattern: proxy URL or None}`` for the worker payload, from ``(url, Route)`` pairs."""
    return {origin_pattern(url): route.proxy for url, route in pairs if route is not None}


_installed: Dict[str, Any] = {}


def install_routes(routes: Optional[Dict[str, Optional[str]]]) -> None:
    """In the evaluation subprocess: every ``httpx`` client created from now on sends requests to the
    listed origins through their route (a mounted transport outranks the environment's proxies and
    the client's default transport for that origin). Calling it again replaces the table."""
    import httpx

    _installed['routes'] = dict(routes or {})
    if 'originals' in _installed:
        return
    originals = {httpx.Client: httpx.Client.__init__, httpx.AsyncClient: httpx.AsyncClient.__init__}
    _installed['originals'] = originals

    def patch(cls, transport_cls):
        original = originals[cls]

        def __init__(self, *args, **kwargs):
            table = _installed.get('routes') or {}
            if table:
                mounts = dict(kwargs.get('mounts') or {})
                options = {'verify': kwargs.get('verify', True), 'cert': kwargs.get('cert'),
                           'http1': kwargs.get('http1', True), 'http2': kwargs.get('http2', False),
                           'limits': kwargs.get('limits', httpx.Limits(max_connections=100, max_keepalive_connections=20))}
                for pattern, proxy in table.items():
                    if pattern not in mounts:
                        mounts[pattern] = transport_cls(proxy=proxy, **options)
                kwargs['mounts'] = mounts
            original(self, *args, **kwargs)

        cls.__init__ = __init__

    patch(httpx.Client, httpx.HTTPTransport)
    patch(httpx.AsyncClient, httpx.AsyncHTTPTransport)


def uninstall_routes() -> None:
    """Undo :func:`install_routes` (tests)."""
    originals = _installed.pop('originals', None)
    _installed.pop('routes', None)
    for cls, init in (originals or {}).items():
        cls.__init__ = init
