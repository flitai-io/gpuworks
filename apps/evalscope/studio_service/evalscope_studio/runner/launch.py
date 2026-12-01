"""Turn a task record into the worker payload: resolve credentials, add the managed fields.

This is the only place where keys meet the TaskConfig, right before the subprocess starts; the
payload travels to the child through the multiprocessing pipe and is never written to disk
(EvalScope masks ``api_key`` in its own ``configs/task_config.yaml``).
"""

import copy
import os
from typing import Any, Dict, Optional

from .. import endpoint_service, netproxy
from .taskstore import SNAPSHOT_DIR


def _merge_headers(gen: Dict[str, Any], headers: Dict[str, str]) -> None:
    if headers:
        gen['extra_headers'] = {**headers, **(gen.get('extra_headers') or {})}


def build_payload(ctx, record: Dict[str, Any], per_run_keys: Optional[Dict[str, str]]) -> Dict[str, Any]:
    """Raises StudioError when a model reference can no longer be resolved (endpoint deleted, key missing)."""
    lib = ctx.library
    task_id = record['task_id']
    work_dir = ctx.tasks.task_dir(task_id)
    tc = copy.deepcopy(record['compiled'])

    creds = endpoint_service.resolve(lib, record['spec']['model'], per_run_keys)
    tc['api_url'] = creds.api_url
    tc['api_key'] = creds.api_key or 'EMPTY'
    tc['generation_config'] = dict(tc.get('generation_config') or {})
    _merge_headers(tc['generation_config'], creds.headers)

    routes = [(creds.api_url, creds.route)]
    judge_ref = record.get('judge_model')
    models = ((tc.get('judge') or {}).get('models')) or []
    if judge_ref and models:
        judge = endpoint_service.resolve(lib, judge_ref, per_run_keys)
        routes.append((judge.api_url, judge.route))
        for entry in models:
            entry['api_url'] = judge.api_url
            entry['api_key'] = judge.api_key or 'EMPTY'
            if judge.headers:
                entry['generation_config'] = dict(entry.get('generation_config') or {})
                _merge_headers(entry['generation_config'], judge.headers)

    tc['work_dir'] = work_dir
    tc['no_timestamp'] = True
    tc['enable_progress_tracker'] = True
    previous_attempts = [a for a in record.get('attempts') or [] if a.get('ended_at')]
    if previous_attempts:
        tc['use_cache'] = work_dir  # resume: reuse predictions and reviews by sample_id
        if record.get('rerun_review'):
            tc['rerun_review'] = True

    # Proxy per endpoint origin (netproxy): the child mounts them on every httpx client, which is how
    # EvalScope's OpenAI clients for the model and the judge get them. Like the keys, never on disk.
    return {'task_config': tc, 'snapshot_dir': os.path.join(work_dir, SNAPSHOT_DIR),
            'plugin_loader': getattr(ctx.provider, 'CHILD_LOADER', None),
            'proxy_routes': netproxy.child_routes(routes)}
