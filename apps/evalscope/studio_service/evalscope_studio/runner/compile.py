"""StudioTaskSpec -> EvalScope TaskConfig dict (no secrets) + plugins summary + estimate (api.md §5).

:func:`compile_spec` never raises for problems in the spec: it collects them as issues
(``{"code", "message", "params", "path"}``) and still returns the best TaskConfig it could build,
so the form/YAML editors can show both. The caller decides whether errors block (task creation)
or not (templates and drafts are saved anyway).

What compile writes and what it leaves to others:

* studio-managed keys (``api_url``, ``api_key``, ``work_dir``, ``use_cache``, ``no_timestamp``,
  ``enable_progress_tracker``, ``dataset_dir``, ``judge.models[].api_url/api_key``) never appear; the
  scheduler adds them when the task starts (:mod:`.launch`);
* ``params`` defaults come from ``GET /info.defaults``; ``timeout`` goes to
  ``generation_config.timeout`` (top-level ``TaskConfig.timeout`` is deprecated in 1.14);
* each benchmark's dataset name and ``dataset_args`` (scoring overrides: extractor -> ordered
  ``filters``, metrics, scorer) and the ``judge`` section come from the library provider
  (:mod:`..hooks`); the core adds built-in existence, the estimate, sandbox and offline checks and
  validates the result with ``TaskConfig`` and the benchmark adapters;
* ``task_config_overrides`` is a JSON merge patch (RFC 7386: ``null`` deletes) applied last.
"""

import copy
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Tuple

import yaml

from .. import endpoint_service, platform
from ..hooks import LibraryProvider
from . import builtin

MANAGED_TOP_LEVEL = ('api_url', 'api_key', 'work_dir', 'use_cache', 'no_timestamp', 'enable_progress_tracker',
                     'dataset_dir')
MANAGED_JUDGE_MODEL = ('api_url', 'api_key')
YAML_HEADER = ('# managed by studio: api_url, api_key, work_dir, use_cache, no_timestamp, enable_progress_tracker, '
               'dataset_dir, judge.models[].api_url/api_key\n')
JUDGED_STRATEGIES = ('llm', 'llm_recall')


@dataclass
class Compiled:
    task_config: Dict[str, Any]
    plugins: Dict[str, List[str]]
    estimate: Dict[str, Any]
    warnings: List[Dict[str, Any]] = field(default_factory=list)
    errors: List[Dict[str, Any]] = field(default_factory=list)
    #: ModelRef of the judge (the task's choice or the template's recommendation), resolved at launch
    judge_model: Optional[Dict[str, Any]] = None

    @property
    def ok(self) -> bool:
        return not self.errors

    def yaml(self) -> str:
        return task_config_yaml(self.task_config)

    def response(self) -> Dict[str, Any]:
        return {'ok': self.ok, 'task_config': self.task_config, 'task_config_yaml': self.yaml(),
                'plugins': self.plugins, 'estimate': self.estimate, 'warnings': self.warnings, 'errors': self.errors}


def task_config_yaml(task_config: Dict[str, Any]) -> str:
    return YAML_HEADER + yaml.safe_dump(task_config, allow_unicode=True, sort_keys=False, default_flow_style=False)


def issue(code: str, message: str, path: Optional[str] = None, **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params, 'path': path}


def warning(code: str, message: str, **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params}


# ---------------------------------------------------------------------------
# merge patches
# ---------------------------------------------------------------------------


def merge_patch(target: Any, patch: Any) -> Any:
    """RFC 7386: dicts merge recursively, ``None`` deletes, everything else (lists included) replaces."""
    if not isinstance(patch, dict):
        return copy.deepcopy(patch)
    result = copy.deepcopy(target) if isinstance(target, dict) else {}
    for key, value in patch.items():
        if value is None:
            result.pop(key, None)
        else:
            result[key] = merge_patch(result.get(key), value)
    return result


def make_patch(base: Any, new: Any) -> Any:
    """The merge patch that turns *base* into *new* (inverse of :func:`merge_patch`)."""
    if not isinstance(base, dict) or not isinstance(new, dict):
        return copy.deepcopy(new)
    patch: Dict[str, Any] = {}
    for key in base:
        if key not in new:
            patch[key] = None
    for key, value in new.items():
        if key not in base:
            patch[key] = copy.deepcopy(value)
        elif base[key] != value:
            patch[key] = make_patch(base[key], value) if isinstance(base[key], dict) and isinstance(value, dict) \
                else copy.deepcopy(value)
    return patch


def managed_fields(task_config_like: Dict[str, Any]) -> List[str]:
    """Studio-managed keys present in a TaskConfig dict or overrides patch (``judge.models[0].api_key``…)."""
    found = [k for k in MANAGED_TOP_LEVEL if k in task_config_like]
    judge = task_config_like.get('judge')
    if isinstance(judge, dict):
        models = judge.get('models')
        models = [models] if isinstance(models, dict) else models if isinstance(models, list) else []
        for i, model in enumerate(models):
            if isinstance(model, dict):
                found.extend(f'judge.models[{i}].{k}' for k in MANAGED_JUDGE_MODEL if k in model)
    return found


# ---------------------------------------------------------------------------
# compile
# ---------------------------------------------------------------------------


class _Compiler:
    def __init__(self, ctx, spec: Dict[str, Any], check_offline: bool):
        self.ctx = ctx
        self.lib = ctx.library
        self.provider: LibraryProvider = ctx.provider or LibraryProvider()
        self.spec = spec
        self.check_offline = check_offline
        self.errors: List[Dict[str, Any]] = []
        self.warnings: List[Dict[str, Any]] = []

    # -- helpers -------------------------------------------------------------

    def _error(self, code, message, path=None, **params):
        self.errors.append(issue(code, message, path, **params))

    def _check_model_ref(self, ref: Optional[Dict[str, Any]], path: str) -> None:
        if not ref:
            return
        if ref.get('source') == 'platform' and not platform.default_api_url():
            self._error('spec.unknown_ref', 'No platform endpoint is configured', path, kind='platform', id=ref.get('model'))
        if ref.get('source') == 'endpoint' and self.lib.endpoints.get(ref.get('endpoint_id', '')) is None:
            self._error('spec.unknown_ref', f"Endpoint {ref.get('endpoint_id')} does not exist", path, kind='endpoint',
                        id=ref.get('endpoint_id'))

    def _absorb(self, entry: Dict[str, Any]) -> None:
        for e in entry.get('errors') or []:
            self.errors.append({'code': e.get('code') or 'spec.task_config_invalid', 'message': e.get('message') or '',
                                'params': dict(e.get('params') or {}), 'path': e.get('path')})
        for w in entry.get('warnings') or []:
            item = {'code': w.get('code') or 'spec.warning', 'message': w.get('message') or '',
                    'params': dict(w.get('params') or {})}
            if item not in self.warnings:
                self.warnings.append(item)

    # -- main ----------------------------------------------------------------

    def run(self) -> Compiled:
        from ..api.info import info_defaults

        spec = self.spec
        defaults = info_defaults()
        params = spec.get('params') or {}
        tc: Dict[str, Any] = {}

        model = spec.get('model')
        if not model:
            self._error('spec.task_config_invalid', 'A model is required', 'model')
        else:
            self._check_model_ref(model, 'model')
            tc['model'] = model['model']
        tc['eval_type'] = 'openai_api'

        datasets: List[str] = []
        dataset_args: Dict[str, Dict[str, Any]] = {}
        per_benchmark_estimate: List[Dict[str, Any]] = []
        refs = [b.get('ref') for b in spec.get('benchmarks') or []]
        if not refs:
            self._error('spec.task_config_invalid', 'At least one benchmark is required', 'benchmarks')
        limit = params.get('limit')
        scoring = spec.get('scoring') or {}
        per_benchmark = scoring.get('per_benchmark') or {}
        requires_sandbox: List[str] = []
        builtin_names: List[str] = []
        samples_by_ref: Dict[str, int] = {}

        for ref in per_benchmark:
            if ref not in refs:
                self._error('spec.unknown_ref', f'{ref} is not one of the task benchmarks',
                            f'scoring.per_benchmark.{ref}', kind='benchmark', id=ref)

        for i, item in enumerate(spec.get('benchmarks') or []):
            ref = item['ref']
            path = f'benchmarks[{i}]'
            kind, name = ref.split(':', 1)
            args = {k: copy.deepcopy(v) for k, v in (item.get('args') or {}).items() if v is not None}
            if ref in refs[:i]:
                self._error('spec.task_config_invalid', f'{ref} is listed twice', path)
                continue
            if kind == 'builtin' and not builtin.exists(name):
                self._error('spec.unknown_benchmark', f'Unknown built-in benchmark {name}', f'{path}.ref', ref=ref)
                continue
            entry = self.provider.benchmark_entry(ref, args, per_benchmark.get(ref), path)
            self._absorb(entry)
            if kind == 'builtin':
                builtin_names.append(name)
                samples = builtin.estimate_samples(name, args.get('subset_list'), limit)
                if 'sandbox' in builtin.requires(name):
                    requires_sandbox.append(ref)
            else:
                counts = entry.get('samples_per_subset') or {}
                subsets = args.get('subset_list') or list(counts)
                samples = sum(min(counts.get(s, 0), limit) if limit else counts.get(s, 0) for s in subsets)
            samples_by_ref[ref] = samples
            per_benchmark_estimate.append({'ref': ref, 'samples': samples})
            dataset = entry.get('dataset') or name
            datasets.append(dataset)
            if entry.get('dataset_args'):
                dataset_args[dataset] = entry['dataset_args']

        tc['datasets'] = datasets
        if dataset_args:
            tc['dataset_args'] = dataset_args
        if limit:
            tc['limit'] = limit
        tc['eval_batch_size'] = params.get('eval_batch_size') or defaults['eval_batch_size']
        repeats = params.get('repeats') or 1
        tc['repeats'] = repeats
        if params.get('seed') is not None:
            tc['seed'] = params['seed']
        tc['generation_config'] = self._generation_config(params, defaults)

        judge_entry = self.provider.judge_entry(scoring.get('judge'), refs)
        self._absorb(judge_entry)
        judge_ref = judge_entry.get('model_ref')
        if judge_entry.get('judge'):
            tc['judge'] = judge_entry['judge']
            self._check_model_ref(judge_ref, 'scoring.judge.model')
        tc['ignore_errors'] = bool(params.get('ignore_errors'))
        tc['analysis_report'] = bool(params.get('analysis_report'))

        sandbox_enabled = bool((spec.get('sandbox') or {}).get('enabled'))
        if requires_sandbox or sandbox_enabled:
            available, reason = platform.sandbox_status()
            if not available:
                for ref in requires_sandbox or ['sandbox']:
                    self._error('spec.sandbox_unavailable', f'{ref} executes code and needs the sandbox ({reason})',
                                'sandbox', ref=ref, reason=reason)
            tc['sandbox'] = {'enabled': True, 'pool_size': platform.sandbox_pool_size(tc['eval_batch_size'])}
            if requires_sandbox and not sandbox_enabled:
                self.warnings.append(warning('spec.sandbox_enabled', 'The sandbox is enabled for code benchmarks',
                                             refs=requires_sandbox))

        overrides = spec.get('task_config_overrides') or {}
        for name in managed_fields(overrides):
            self._error('spec.managed_field', f'{name} is managed by the studio', f'task_config_overrides.{name}',
                        field=name)
        if overrides and not any(e['code'] == 'spec.managed_field' for e in self.errors):
            tc = merge_patch(tc, overrides)

        self._validate_task_config(tc, builtin_names)
        if self.check_offline:
            self._offline(tc)

        judge_cfg = tc.get('judge') or {}
        judged = 0
        if judge_cfg:
            strategy = judge_cfg.get('strategy') or 'auto'
            for ref, samples in samples_by_ref.items():
                # custom benchmarks take the judge path; built-ins only when the strategy forces it (upper bound)
                if ref.startswith('custom:') or strategy in JUDGED_STRATEGIES:
                    judged += samples
        samples = sum(e['samples'] for e in per_benchmark_estimate)
        judge_repeats = int(judge_cfg.get('repeats') or 1)
        estimate = {'samples': samples, 'model_requests': samples * repeats,
                    'judge_requests': judged * repeats * judge_repeats, 'per_benchmark': per_benchmark_estimate}
        plugins = self.provider.plugins_summary(spec)
        return Compiled(task_config=tc, plugins=plugins, estimate=estimate, warnings=self.warnings,
                        errors=self.errors, judge_model=judge_ref)

    def _generation_config(self, params: Dict[str, Any], defaults: Dict[str, Any]) -> Dict[str, Any]:
        gen: Dict[str, Any] = {}
        max_tokens = params.get('max_tokens') or defaults.get('max_tokens')
        if max_tokens:
            gen['max_tokens'] = max_tokens
        timeout = params.get('timeout') or defaults.get('timeout')
        if timeout:
            gen['timeout'] = timeout
        for key in ('temperature', 'top_p'):
            if params.get(key) is not None:
                gen[key] = params[key]
        disable = params.get('disable_thinking')
        if disable is None:
            disable = defaults.get('disable_thinking', True)
        if disable:
            gen['extra_body'] = {'chat_template_kwargs': {'enable_thinking': False}}
        extra = params.get('generation_extra') or {}
        return merge_patch(gen, extra) if extra else gen

    def _validate_task_config(self, tc: Dict[str, Any], builtin_names: List[str]) -> None:
        from evalscope.api.registry import get_benchmark
        from evalscope.config import TaskConfig
        from pydantic import ValidationError

        probe = copy.deepcopy(tc)
        probe.setdefault('model', 'studio-validation')
        try:
            config = TaskConfig.from_dict(probe)
        except ValidationError as exc:
            for err in exc.errors(include_url=False):
                loc = '.'.join(str(p) for p in err.get('loc', ()))
                self._error('spec.task_config_invalid', err.get('msg', 'invalid value'), f'task_config.{loc}' if loc else
                            'task_config')
            return
        except Exception as exc:  # noqa: BLE001 - TaskConfig validators raise plain errors too
            self._error('spec.task_config_invalid', f'{type(exc).__name__}: {exc}', 'task_config')
            return
        for i, name in enumerate(builtin_names):
            try:
                get_benchmark(name, config)
            except Exception as exc:  # noqa: BLE001 - bad dataset_args (unknown extra_params key, ...)
                self._error('spec.task_config_invalid', f'{name}: {type(exc).__name__}: {exc}',
                            f'task_config.dataset_args.{name}', ref=f'builtin:{name}')

    def _offline(self, tc: Dict[str, Any]) -> None:
        from evalscope.service.utils import dataset_cache

        try:
            message = dataset_cache.offline_check(tc)
        except Exception:  # noqa: BLE001 - the check is advisory
            return
        if not message:
            return
        missing = [{'benchmark': name, 'dataset_id': dataset_id,
                    'command': f'modelscope download --dataset {dataset_id} --cache_dir ./cache'}
                   for name, dataset_id in dataset_cache.missing_datasets(tc)]
        self._error('spec.dataset_offline', message, 'benchmarks', missing=missing)


def compile_spec(ctx, spec: Dict[str, Any], check_offline: bool = True) -> Compiled:
    """Compile a validated StudioTaskSpec (``StudioTaskSpec.model_dump()``)."""
    return _Compiler(ctx, spec, check_offline).run()


def model_refs_of(spec: Dict[str, Any], compiled: Optional[Compiled] = None) -> Tuple[Dict, Optional[Dict]]:
    """``(model_ref, judge_model_ref)``; the judge ref comes from compile (template default included)."""
    judge_ref = compiled.judge_model if compiled is not None else ((spec.get('scoring') or {}).get('judge') or {}).get('model')
    return spec.get('model'), judge_ref


def needs_per_run_keys(lib, spec: Dict[str, Any], compiled: Optional[Compiled] = None) -> Tuple[str, ...]:
    return endpoint_service.per_run_endpoints(lib, [r for r in model_refs_of(spec, compiled) if r])
