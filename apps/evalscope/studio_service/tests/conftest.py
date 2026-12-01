"""Shared fixtures: a classic service app with Eval Studio mounted on temporary directories.

Runs where the patched EvalScope 1.14 is importable, e.g. inside the image (the image build's test stage runs it
too); from the repository root:

    docker run --rm -v $PWD/apps:/apps -w /apps/evalscope/studio_service \
        gpuworks/app-evalscope:1.14.0-r7 sh -c 'pip install -q pytest && python -m pytest -q -p no:cacheprovider tests'
"""

import os
import sys

import pytest

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))  # evalscope_studio without installing
sys.path.insert(0, HERE)  # helper modules importable by spawn children too

_ENV_TO_CLEAR = (
    'EVALSCOPE_DEFAULT_API_URL', 'EVALSCOPE_DEFAULT_API_KEY', 'EVALSCOPE_DEFAULT_TIMEOUT', 'EVALSCOPE_DEFAULT_MAX_TOKENS',
    'EVALSCOPE_DATASETS_OFFLINE', 'EVALSCOPE_DATASET_CACHE_IMPORT', 'EVALSCOPE_CUSTOM_DATASET_DIR', 'DOCKER_HOST',
    'EVALSCOPE_UI_DEFAULT', 'EVALSCOPE_STUDIO_DIR', 'EVALSCOPE_STUDIO_MAX_PARALLEL', 'EVALSCOPE_STUDIO_SCORER_TIMEOUT',
    'EVALSCOPE_STUDIO_STATIC_DIR', 'EVALSCOPE_STUDIO_IMAGE_REVISION',  # the image sets the revision,
    'EVALSCOPE_STUDIO_IMAGE', 'EVALSCOPE_STUDIO_BUNDLED_DATASETS',  # its reference and the bundled datasets
    'GPUWORKS_BASE_PATH', 'GPUWORKS_IDENTITY_SECRET',  # the platform's entry (tests set them per case)
    'http_proxy', 'HTTP_PROXY', 'https_proxy', 'HTTPS_PROXY', 'all_proxy', 'ALL_PROXY', 'no_proxy', 'NO_PROXY',
)


@pytest.fixture(autouse=True)
def _clean_env(request, monkeypatch):
    if os.path.dirname(str(request.node.path)) != HERE:
        return  # tests in sub-directories (tests/studio_b) manage their own environment
    for name in _ENV_TO_CLEAR:
        monkeypatch.delenv(name, raising=False)
    from evalscope_studio import platform
    from evalscope_studio.offline import bundle

    platform.forget_sandbox_probe()
    monkeypatch.setattr(bundle, '_last', None)


@pytest.fixture
def outputs_dir(tmp_path, monkeypatch):
    from evalscope.service.utils import log as service_log

    path = tmp_path / 'outputs'
    path.mkdir()
    monkeypatch.setattr(service_log, 'OUTPUT_DIR', str(path))
    return str(path)


@pytest.fixture
def make_studio(tmp_path, outputs_dir):
    """Factory: ``make_studio(**settings_overrides) -> (app, ctx)``; the scheduler is not started."""
    from evalscope.service.app import create_app

    from evalscope_studio.app import mount
    from evalscope_studio.settings import Settings

    apps = []

    def factory(**overrides):
        values = dict(library_dir=str(tmp_path / 'library'), outputs_dir=outputs_dir,
                      static_dir=str(tmp_path / 'static'), start_scheduler=False, scheduler_interval=0.05)
        values.update(overrides)
        app = create_app(outputs=outputs_dir)
        app.config['TESTING'] = True
        ctx = mount(app, Settings.from_env(**values))
        apps.append(ctx)
        return app, ctx

    yield factory
    for ctx in apps:
        if ctx.scheduler is not None and hasattr(ctx.scheduler, 'shutdown'):
            ctx.scheduler.shutdown()
        stop = ctx.caches.get('upload_cleanup_stop')
        if stop is not None:
            stop.set()
    from evalscope_studio import library_b

    library_b.uninstall()


@pytest.fixture
def studio(make_studio):
    app, ctx = make_studio()
    return app.test_client(), ctx


@pytest.fixture
def fake_lib(tmp_path):
    from fake_library import FakeLibrary

    return FakeLibrary(str(tmp_path / 'fake-lib'))


@pytest.fixture
def lstudio(make_studio, fake_lib, monkeypatch):
    """Studio with a platform endpoint configured and the fake library provider."""
    monkeypatch.setenv('EVALSCOPE_DEFAULT_API_URL', 'http://127.0.0.1:9/v1')
    app, ctx = make_studio()
    ctx.provider = fake_lib
    return app.test_client(), ctx
