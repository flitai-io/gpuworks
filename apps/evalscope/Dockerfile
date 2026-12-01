# EvalScope service image with the patches in ./patches applied, plus Eval Studio
# (see README.md).
#
# Build with ./build.sh, which puts the upstream source tree (upstream-src.tar.gz),
# the NLTK punkt_tab tokenizer (punkt_tab.zip) and the studio sources into the
# build context. Stages:
#   source      - upstream tag source, version-checked, patched with `git apply`
#   web         - npm ci, lint, vitest, drift checks and the production build of the classic Web UI
#   studio-web  - npm ci, lint, type check, vitest, contract drift and the build of the Eval Studio front end
#   runtime-base - python slim + `pip install evalscope[service,perf,ifeval,ifbench,sandbox]==<version>`
#                 (no torch), patched service package and Web UI swapped into site-packages, NLTK
#                 punkt_tab, and the evalscope_studio package with the studio front end inside
#   bundled-datasets - the small datasets pinned by datasets-bundled.lock.json (quick check-up suite
#                 and a few more), from datasets-source/ or ModelScope, verified against the lock
#   runtime     - runtime-base + the bundled datasets (read-only, seeded into MODELSCOPE_CACHE at start)
#   test        - runtime + pytest: upstream service tests, the patch's own tests, the studio's tests
#                 and smoke tests of the installed packages
# The final image is `runtime`; it contains no node toolchain.

ARG PYTHON_IMAGE=python:3.12-slim
ARG NODE_IMAGE=node:22-bookworm

FROM ${NODE_IMAGE} AS source
ARG EVALSCOPE_VERSION
WORKDIR /src
COPY upstream-src.tar.gz /tmp/upstream-src.tar.gz
COPY patches/ /patches/
RUN set -eux; \
    test -n "${EVALSCOPE_VERSION}"; \
    tar -xzf /tmp/upstream-src.tar.gz --strip-components=1 -C /src; \
    grep -Eq "^__version__ = ['\"]${EVALSCOPE_VERSION}['\"]" evalscope/version.py \
      || { echo "upstream source is not evalscope ${EVALSCOPE_VERSION}:"; cat evalscope/version.py; exit 1; }; \
    mkdir -p /pristine && cp -a evalscope/service /pristine/service; \
    git init -q . && git apply --verbose /patches/*.patch

FROM source AS web
ARG NPM_REGISTRY=https://registry.npmjs.org
WORKDIR /src/evalscope/web
RUN set -eux; \
    npm ci --registry="${NPM_REGISTRY}" --no-audit --no-fund; \
    npm run lint; \
    npm test; \
    npm run drift; \
    npm run build; \
    test -f dist/index.html

# Eval Studio front end. The contract check here is schema -> TypeScript (drift:ts);
# the models -> schema half runs in the test stage, where EvalScope is installed.
FROM ${NODE_IMAGE} AS studio-web
ARG NPM_REGISTRY=https://registry.npmjs.org
WORKDIR /src/studio
COPY studio/package.json studio/package-lock.json ./
RUN npm ci --registry="${NPM_REGISTRY}" --no-audit --no-fund
COPY studio/ ./
RUN set -eux; \
    npm run lint; \
    npm run typecheck; \
    npm test; \
    npm run drift:ts; \
    npm run build; \
    test -f dist/index.html; \
    test -f dist/classic-link.js

FROM ${PYTHON_IMAGE} AS runtime-base
ARG EVALSCOPE_VERSION
ARG PIP_INDEX_URL=https://pypi.org/simple
ENV PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1
# Benchmark extras: ifeval/ifbench (langdetect, emoji, syllapy) and the code sandbox client
# (ms-enclave[docker]); BLEU, IFEval and IFBench tokenize with NLTK punkt_tab (below).
# The wheel cache lives in a BuildKit cache mount (not in the image), so a rebuild that does
# miss this layer downloads nothing it has fetched before.
# EvalScope 1.14 does not bound openai; openai 3 (httpx2) ignores the per-endpoint proxy
# routes the studio mounts on httpx and fails its real-evaluation tests, so stay on 2.x.
RUN --mount=type=cache,target=/root/.cache/pip \
    pip install -i "${PIP_INDEX_URL}" \
      "evalscope[service,perf,ifeval,ifbench,sandbox]==${EVALSCOPE_VERSION}" "openai>=1,<3" \
    && python -c "import langdetect, emoji, syllapy, ms_enclave, docker, nltk"
# Time zone data, so a container started with TZ=<Area/City> reports local
# times (the Debian slim base already ships tzdata; install it on bases that do not).
RUN set -eux; \
    if [ ! -f /usr/share/zoneinfo/Asia/Shanghai ]; then \
      apt-get update && apt-get install -y --no-install-recommends tzdata && rm -rf /var/lib/apt/lists/*; \
    fi; \
    test "$(TZ=Asia/Shanghai date +%z)" = "+0800"
# NLTK data is downloaded at run time by default, which fails offline: ship punkt_tab
# in a directory NLTK searches by default.
COPY punkt_tab.zip /tmp/punkt_tab.zip
RUN set -eux; \
    mkdir -p /usr/share/nltk_data/tokenizers; \
    python -c "import zipfile; zipfile.ZipFile('/tmp/punkt_tab.zip').extractall('/usr/share/nltk_data/tokenizers')"; \
    rm /tmp/punkt_tab.zip; \
    python -c "import nltk; nltk.data.find('tokenizers/punkt_tab/english/'); print(nltk.sent_tokenize('One. Two.'))"
COPY --from=source /pristine/service /tmp/patch/pristine-service
COPY --from=source /src/evalscope/service /tmp/patch/service
COPY --from=web /src/evalscope/web/dist /tmp/patch/web-dist
COPY --from=source /src/LICENSE /usr/share/doc/evalscope/LICENSE
COPY NOTICE /usr/share/doc/evalscope/NOTICE
COPY patches/ /usr/share/doc/evalscope/patches/
# Swap in the patched service package and Web UI. The installed wheel must
# match the tag source exactly before the swap, otherwise the patch would be
# applied on top of something it was not written for.
RUN set -eux; \
    site="$(python -c 'import evalscope, os; print(os.path.dirname(evalscope.__file__))')"; \
    diff -r -x __pycache__ "${site}/service" /tmp/patch/pristine-service; \
    rm -rf "${site}/service" "${site}/web/dist"; \
    cp -a /tmp/patch/service "${site}/service"; \
    cp -a /tmp/patch/web-dist "${site}/web/dist"; \
    cp /usr/share/doc/evalscope/NOTICE "${site}/web/dist/NOTICE.txt"; \
    rm -rf /tmp/patch; \
    python -c "import evalscope.service.app as a; a.create_app()"; \
    evalscope --help > /dev/null
# Eval Studio: our own package (no new Python dependency; --no-deps keeps every
# installed version as is) with the front end in evalscope_studio/static/.
COPY studio_service/ /tmp/studio_service/
COPY --from=studio-web /src/studio/dist/ /tmp/studio_service/evalscope_studio/static/
RUN set -eux; \
    pip install --no-cache-dir --no-deps -i "${PIP_INDEX_URL}" /tmp/studio_service; \
    rm -rf /tmp/studio_service /root/.cache; \
    static="$(python -c 'import evalscope_studio, os; print(os.path.join(os.path.dirname(evalscope_studio.__file__), "static"))')"; \
    test -f "${static}/index.html"; \
    test -f "${static}/classic-link.js"; \
    evalscope-studio --help > /dev/null
WORKDIR /app
# Declared here, after the slow layers: an ARG is part of the cache key of every later RUN, so
# declaring it at the top made each new revision reinstall all of EvalScope's dependencies.
ARG IMAGE_REVISION=
ENV MODELSCOPE_CACHE=/cache \
    HF_HOME=/cache/hf \
    EVALSCOPE_OUTPUT_DIR=/data/outputs \
    EVALSCOPE_SERVICE_RUNNER=evalscope_studio.cli:run_service \
    EVALSCOPE_STUDIO_IMAGE_REVISION=${IMAGE_REVISION}
EXPOSE 9000
CMD ["evalscope-studio", "serve", "--host", "0.0.0.0", "--port", "9000", "--outputs", "/data/outputs"]

# Datasets baked into the image (README.md, "Bundled datasets"): the snapshots datasets-bundled.lock.json names,
# from datasets-source/ when build.sh was given EVALSCOPE_DATASETS_SOURCE, else from ModelScope,
# and either way checked file by file against the lock's sha256. Read-only; `serve` seeds them
# into MODELSCOPE_CACHE at start.
FROM runtime-base AS bundled-datasets
COPY datasets-bundled.lock.json /tmp/bundle/lock.json
COPY datasets-source/ /tmp/bundle/source/
RUN set -eux; \
    source=""; \
    if [ -d /tmp/bundle/source/datasets ]; then source="--source /tmp/bundle/source"; fi; \
    evalscope-studio bundle-datasets --lock /tmp/bundle/lock.json --out /opt/evalscope/datasets-bundled ${source}; \
    chmod -R a-w /opt/evalscope/datasets-bundled; \
    rm -rf /tmp/bundle /root/.cache

FROM runtime-base AS runtime
ARG IMAGE_REF=
COPY --from=bundled-datasets /opt/evalscope/datasets-bundled /opt/evalscope/datasets-bundled
ENV EVALSCOPE_STUDIO_BUNDLED_DATASETS=/opt/evalscope/datasets-bundled \
    EVALSCOPE_STUDIO_IMAGE=${IMAGE_REF}

FROM runtime AS test
ARG PIP_INDEX_URL=https://pypi.org/simple
RUN pip install --no-cache-dir -i "${PIP_INDEX_URL}" pytest
COPY --from=source /src /src
WORKDIR /src
# Upstream service/report endpoint tests (the CI set of upstream's frontend
# workflow) plus the patch's own tests, then a smoke test of the installed
# package: patched endpoints answer and the patched Web UI is served.
RUN set -eux; \
    python -m pytest -q -p no:cacheprovider tests/service tests/report/test_report_endpoints.py; \
    cd / && python - <<'EOF'
from evalscope.service.app import create_app

client = create_app().test_client()
assert client.get('/api/v1/service/defaults').get_json() == {
    'api_url': None, 'has_api_key': False, 'models': [], 'timeout': None, 'max_tokens': None,
    'custom_datasets': False, 'dataset_cache': False, 'datasets_offline': None,
}
assert client.get('/api/v1/service/tasks').status_code == 200
assert client.get('/api/v1/datasets/custom').status_code == 404
assert client.get('/api/v1/datasets/cache').status_code == 404
page = client.get('/')
assert page.status_code == 200 and b'<div id="root">' in page.data, page.data[:200]
print('smoke ok')
EOF
# Eval Studio: its pytest suite (with the committed contract schema next to it, so the
# models -> schema drift check runs), then a smoke test of the installed package.
COPY studio_service/ /src-studio/studio_service/
COPY datasets-bundled.lock.json /src-studio/datasets-bundled.lock.json
COPY identity_golden.json /src-studio/identity_golden.json
COPY studio/src/api/generated/contracts.schema.json /src-studio/studio/src/api/generated/contracts.schema.json
WORKDIR /src-studio/studio_service
RUN set -eux; \
    python -m pytest -q -rs -p no:cacheprovider tests; \
    python -m evalscope_studio.schemas.export --check ../studio/src/api/generated/contracts.schema.json; \
    cd / && python - <<'EOF'
import os
import tempfile

root = tempfile.mkdtemp()
os.environ['EVALSCOPE_STUDIO_DIR'] = os.path.join(root, 'studio')
os.environ['EVALSCOPE_OUTPUT_DIR'] = os.path.join(root, 'outputs')
os.makedirs(os.environ['EVALSCOPE_OUTPUT_DIR'])

from evalscope_studio.app import create_studio_app
from evalscope_studio.settings import Settings

settings = Settings.from_env(start_scheduler=False)
client = create_studio_app(outputs=os.environ['EVALSCOPE_OUTPUT_DIR'], settings=settings).test_client()
info = client.get('/api/v1/studio/info')
assert info.status_code == 200 and info.get_json()['ui_default'] == 'studio', info.data[:300]
root_page = client.get('/?lang=en')
assert root_page.status_code == 302 and root_page.headers['Location'].endswith('/studio/?lang=en'), root_page.headers
spa = client.get('/studio/tasks')
assert spa.status_code == 200 and b'<div id="root">' in spa.data and b'/studio/assets/' in spa.data, spa.data[:300]
assert client.get('/studio/classic-link.js').status_code == 200
classic = client.get('/dashboard')
assert classic.status_code == 200 and b'/studio/classic-link.js' in classic.data, classic.data[:300]
# No inline script in either page: their Content-Security-Policy allows scripts from the app only.
assert b'<script>' not in spa.data and b'<script>' not in classic.data, classic.data[:600]
csp = spa.headers['Content-Security-Policy']
assert "script-src 'self'" in csp and classic.headers['Content-Security-Policy'] == csp, (csp, classic.headers)
# Below a base path, as on the platform: both built front ends load their assets from below it.
based = create_studio_app(outputs=os.environ['EVALSCOPE_OUTPUT_DIR'],
                          settings=Settings.from_env(start_scheduler=False, base_path='/app/evalscope')).test_client()
spa = based.get('/app/evalscope/studio/tasks')
assert spa.status_code == 200 and b'"/app/evalscope/studio/assets/' in spa.data and b'"./' not in spa.data, spa.data[:400]
assert b'<meta name="evalscope-base-path" content="/app/evalscope">' in spa.data
classic = based.get('/app/evalscope/dashboard')
assert classic.status_code == 200 and b'"/app/evalscope/assets/' in classic.data and b'"./' not in classic.data, classic.data[:600]
assert b'/app/evalscope/studio/classic-link.js' in classic.data
assert based.get('/studio/').status_code == 404 and based.get('/health').status_code == 200
# The bundled datasets: seeded into an empty cache they make the quick check-up pass the offline check.
import json
from evalscope.service.utils import dataset_cache
from evalscope_studio.offline import bundle

with open('/src-studio/datasets-bundled.lock.json') as f:
    locked = json.load(f)['benchmarks']
assert bundle.bundled_benchmarks() == locked, bundle.bundled_benchmarks()
os.environ['MODELSCOPE_CACHE'] = os.path.join(root, 'cache')
os.environ['EVALSCOPE_DATASETS_OFFLINE'] = '1'
result = bundle.seed()
assert not result.failed and len(result.seeded) == len(set(locked.values())), result
assert dataset_cache.offline_check({'datasets': ['gsm8k', 'arc', 'ifeval']}) is None
offline = client.get('/api/v1/studio/info').get_json()['offline']
assert offline['bundled_benchmarks'] == sorted(locked) and offline['image'] == (os.environ.get('EVALSCOPE_STUDIO_IMAGE') or None), offline
print('studio smoke ok')
EOF

FROM runtime

LABEL org.opencontainers.image.title="gpuworks app: EvalScope model evaluation" \
      org.opencontainers.image.licenses="Apache-2.0"
