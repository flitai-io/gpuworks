"""Response headers for serving the app on a shared origin (the platform's console, below a path).

* Every response: ``X-Content-Type-Options: nosniff`` and ``Referrer-Policy: same-origin``; no
  CORS headers (the classic service enables CORS for every origin; the UIs are same-origin, so
  nothing needs it, and it would let any web page drive a service reachable without a login).
* The app's own pages (the Eval Studio and classic ``index.html``): a restrictive
  Content-Security-Policy (:data:`APP_PAGE_CSP`), scripts only from the app itself.
* Any other active document (HTML, SVG, XML) the service sends: generated evaluation and perf
  reports, Plotly charts, media files read from disk, all of which carry model, dataset or user
  text. They get ``Content-Security-Policy: sandbox`` without ``allow-same-origin``
  (:data:`SANDBOX_CSP`): their scripts still run (the charts need them), but in an opaque origin,
  so they cannot read or act as the console or the app, whether opened in a tab or a frame.
"""

from flask import Flask, request

APP_PAGE_CSP = ("default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "
                "img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self'; media-src 'self' blob:; "
                "frame-src 'self'; worker-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'self'; "
                "frame-ancestors 'self'")
SANDBOX_CSP = 'sandbox allow-scripts allow-popups allow-popups-to-escape-sandbox allow-downloads'

#: Media types a browser renders as an active document (scripts, links, forms).
ACTIVE_TYPES = frozenset(('text/html', 'application/xhtml+xml', 'image/svg+xml', 'text/xml', 'application/xml',
                          'application/xslt+xml', 'text/xsl'))

#: Endpoints serving the two single-page apps (their index.html and built assets).
APP_PAGE_ENDPOINTS = frozenset(('studio_ui.studio_spa', 'serve_spa'))


def is_app_page(endpoint, mimetype) -> bool:
    return endpoint in APP_PAGE_ENDPOINTS and mimetype == 'text/html'


def apply_headers(response, endpoint):
    headers = response.headers
    headers['X-Content-Type-Options'] = 'nosniff'
    headers.setdefault('Referrer-Policy', 'same-origin')
    for name in [k for k in headers.keys() if k.lower().startswith('access-control-')]:
        del headers[name]
    mimetype = (response.mimetype or '').lower()
    if is_app_page(endpoint, mimetype):
        headers['Content-Security-Policy'] = APP_PAGE_CSP
        headers['X-Frame-Options'] = 'SAMEORIGIN'
    elif mimetype in ACTIVE_TYPES:
        headers['Content-Security-Policy'] = SANDBOX_CSP
    return response


def install_security_headers(app: Flask) -> None:
    @app.after_request
    def _security_headers(response):
        return apply_headers(response, request.endpoint)
