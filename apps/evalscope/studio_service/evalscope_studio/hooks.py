"""The seam between the task core (compile, snapshot, scheduler, catalog) and the library modules.

Custom benchmarks, extractors, judge templates and Python scorers are owned by the library side
(backend B: ``benchmarks/``, ``scoring/``, ``plugins/``, ``results/``). The core reaches them only
through a :class:`LibraryProvider`, whose methods mirror B's functions one to one:

| provider method | library function |
|---|---|
| ``benchmark_entry(ref, args, per_benchmark, path)`` | ``plugins.compile_hooks.benchmark_entry`` |
| ``judge_entry(judge, refs)`` | ``plugins.compile_hooks.judge_entry`` |
| ``plugins_summary(spec)`` | ``plugins.compile_hooks.plugins_summary`` |
| ``judge_customizable(name)`` | ``plugins.compile_hooks.builtin_judge_customizable`` |
| ``build_snapshot(spec, snapshot_dir)`` | ``plugins.snapshot.build_snapshot`` |
| ``library_drift(snapshot)`` | ``plugins.snapshot.library_drift`` |
| ``catalog_entries()`` | ``benchmarks.store.catalog_entries`` |
| ``custom_benchmark_detail(name)`` | ``benchmarks.store.get_benchmark`` (the ``meta`` of ``GET /catalog/benchmarks/custom:<name>``) |
| ``cleanup_uploads()`` | ``benchmarks.uploads.cleanup_expired(force=True)`` |
| ``preflight(spec, api_keys)`` | ``plugins.tool_call.preflight`` (blocks tool-call benchmarks on engines without tool calls) |
| ``CHILD_LOADER`` (called in the evaluation subprocess) | ``plugins.snapshot.load_plugins(snapshot_dir)`` |

:mod:`.library_b` adapts B's modules when they are installed (``evalscope_studio._compat`` exists);
without them the base class below serves built-in benchmarks only and reports every custom
reference as unknown. Problems are returned as ``{"code", "message", "params", "path"}`` dicts.
"""

import copy
from typing import Any, Callable, Dict, List, Optional


def problem(code: str, message: str, path: Optional[str], **params) -> Dict[str, Any]:
    return {'code': code, 'message': message, 'params': params, 'path': path}


class LibraryProvider:
    """No library installed: built-in benchmarks with plain ``dataset_args``; nothing custom exists."""

    #: ``module:function`` the worker calls with the snapshot directory before ``run_task``; None = nothing
    CHILD_LOADER: Optional[str] = None

    def benchmark_entry(self, ref: str, args: Dict[str, Any], per_benchmark: Optional[Dict[str, Any]],
                        path: str) -> Dict[str, Any]:
        """``{"dataset", "dataset_args", "samples_per_subset", "errors", "warnings"}`` for one benchmark."""
        kind, name = ref.split(':', 1)
        errors: List[Dict[str, Any]] = []
        out_args = copy.deepcopy(args or {})
        pb = per_benchmark or {}
        if kind != 'builtin':
            errors.append(problem('spec.unknown_benchmark', f'{ref} does not exist', path, ref=ref))
        if pb.get('extractor_id'):
            errors.append(problem('spec.unknown_ref', f"Extractor {pb['extractor_id']} not found", path,
                                  kind='extractor', id=pb['extractor_id']))
        if pb.get('scorer'):
            errors.append(problem('spec.unknown_ref', f"Scorer {pb['scorer']} not found", path, kind='scorer',
                                  id=pb['scorer']))
        if pb.get('metrics') is not None:
            if 'metric_list' in out_args:
                errors.append(problem('spec.conflicting_fields', 'metrics and args.metric_list both given', path,
                                      fields=['metrics', 'args.metric_list']))
            out_args['metric_list'] = list(pb['metrics'])
        return {'dataset': name, 'dataset_args': out_args, 'samples_per_subset': None, 'errors': errors,
                'warnings': []}

    def judge_entry(self, judge: Optional[Dict[str, Any]], refs: List[str]) -> Dict[str, Any]:
        """``{"judge": {...} | None, "model_ref": ModelRef | None, "errors", "warnings"}``."""
        if not judge:
            return {'judge': None, 'model_ref': None, 'errors': [], 'warnings': []}
        return {'judge': None, 'model_ref': None, 'warnings': [], 'errors': [
            problem('spec.unknown_ref', f"Judge template {judge.get('template_id')} not found",
                    'scoring.judge.template_id', kind='judge', id=judge.get('template_id'))]}

    def plugins_summary(self, spec: Dict[str, Any]) -> Dict[str, List[str]]:
        return {'benchmarks': [], 'scorers': []}

    def judge_customizable(self, name: str) -> Optional[bool]:
        return None

    def build_snapshot(self, spec: Dict[str, Any], snapshot_dir: str) -> Dict[str, Dict[str, int]]:
        """Freeze the library objects *spec* uses into *snapshot_dir*; returns ``{kind: {id: revision}}``."""
        return {}

    def library_drift(self, snapshot: Dict[str, Dict[str, int]]) -> List[Dict[str, Any]]:
        return []

    def custom_benchmark_names(self) -> List[str]:
        return [e['ref'].split(':', 1)[1] for e in self.catalog_entries()]

    def catalog_entries(self) -> List[Dict[str, Any]]:
        """Custom benchmarks as ``GET /catalog/benchmarks`` items."""
        return []

    def custom_benchmark_detail(self, name: str) -> Optional[Dict[str, Any]]:
        """The CustomBenchmark object (api.md §9), or None when it does not exist."""
        return None

    def cleanup_uploads(self) -> None:
        return None

    def preflight(self, spec: Dict[str, Any], api_keys: Dict[str, str]) -> None:
        """Checks against the model before tasks are created (raise ``StudioError`` to refuse)."""
        return None


ProviderFactory = Callable[[Any], LibraryProvider]
_factory: Optional[ProviderFactory] = None


def register_library_provider(factory: ProviderFactory) -> None:
    global _factory
    _factory = factory


def make_library_provider(ctx: Any) -> LibraryProvider:
    if _factory is not None:
        return _factory(ctx)
    from . import library_b

    provider = library_b.install(ctx)
    return provider if provider is not None else LibraryProvider()


def load_child_plugins(loader: Optional[str], snapshot_dir: str) -> None:
    """In the evaluation subprocess: call ``module:function(snapshot_dir)``."""
    if not loader:
        return
    import importlib

    module_name, _, function = loader.partition(':')
    getattr(importlib.import_module(module_name), function)(snapshot_dir)
