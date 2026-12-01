"""Entry point of the evaluation subprocess (spawned by the patched ``run_in_subprocess``).

The service runs evaluations in a *spawn* child, so anything registered in the parent (custom
benchmarks, scorer metrics) does not exist there: the child registers the task's plugins from
its snapshot first, then calls ``run_task`` (design.md §2.2, constraint 1).

payload::

    {"task_config": {... TaskConfig dict with api_url/api_key/work_dir resolved ...},
     "snapshot_dir": "<task>/studio_snapshot",
     "plugin_loader": "evalscope_studio.plugins.snapshot:load_plugins" | null,
     "proxy_routes": {"https://api.example.com": "http://proxy:3128" | null, ...}}

The loader (the library side's) is called for every task, also without custom benchmarks: it
registers the studio filters that extractors may use.
"""

import os
from typing import Any, Callable, Dict, Optional

from .. import netproxy
from ..hooks import load_child_plugins

#: Environment variables removed before any user code (scorers) is imported: the TaskConfig
#: already carries the keys this run needs.
SECRET_ENV = ('EVALSCOPE_DEFAULT_API_KEY', 'OPENAI_API_KEY')


def run_eval(payload: Dict[str, Any], evaluate: Optional[Callable[[Dict[str, Any]], Any]] = None):
    """Child entry point. *evaluate* replaces ``run_task`` (tests); everything before it is the same."""
    for name in SECRET_ENV:
        os.environ.pop(name, None)
    netproxy.install_routes(payload.get('proxy_routes'))
    load_child_plugins(payload.get('plugin_loader'), payload.get('snapshot_dir'))
    if evaluate is not None:
        return evaluate(payload)

    from evalscope.config import TaskConfig
    from evalscope.run import run_task

    config = TaskConfig.from_dict(payload['task_config'])
    config.no_timestamp = True
    config.enable_progress_tracker = True
    return run_task(config)
