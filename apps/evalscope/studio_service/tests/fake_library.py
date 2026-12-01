"""A LibraryProvider standing in for the library modules (backend B) in task-core tests.

It follows the provider contract in ``evalscope_studio/hooks.py`` and mirrors the semantics of B's
``plugins.compile_hooks`` / ``plugins.snapshot`` (dataset ``studio_<name>``, extractor -> ordered
``filters``, metric overrides plus the scorer's report metric, scorer on a built-in = extra metric
``studio_scorer_<name>`` with a ``spec.scorer_diagnostic`` warning, a custom benchmark's own judge template
used when the task names none, problems as dicts with ``path`` = ``benchmarks[i]``), so the core is
exercised with the shapes it gets in production. ``test_library_b.py`` runs the real modules.
"""

import copy
import json
import os
from typing import Any, Dict, List, Optional

from evalscope_studio.hooks import LibraryProvider, problem

STRICT = {
    'id': 'builtin:strict-correctness', 'builtin': True, 'name': 'Strict', 'description': '', 'score_type': 'pattern',
    'system_prompt': None,
    'prompt_template': 'Q: {question}\nGold: {gold}\nAnswer: {pred}\nScale:\n{scale}',
    'labels': [{'label': 'A', 'score': 1.0, 'description': 'correct'}, {'label': 'B', 'score': 0.0, 'description': 'wrong'}],
    'requires_reference': True, 'default_judge_model': None,
    'generation_config': {'temperature': 0, 'max_tokens': 1024}, 'repeats': 1, 'aggregation': 'mean', 'revision': 1,
}


class FakeLibrary(LibraryProvider):
    CHILD_LOADER = None

    def __init__(self, root: str):
        self.root = root
        self.benchmarks: Dict[str, Dict[str, Any]] = {}
        self.extractors: Dict[str, Dict[str, Any]] = {
            'builtin:last-line': {'revision': 1, 'filters': [
                {'name': 'remove_until', 'args': {'delimiter': '</think>'}},
                {'name': 'regex', 'args': {'regex_pattern': r'([^\n]+)\s*$', 'group_select': -1}}]},
        }
        self.judges: Dict[str, Dict[str, Any]] = {'builtin:strict-correctness': copy.deepcopy(STRICT)}
        self.scorers: Dict[str, Dict[str, Any]] = {}
        self.customizable: Dict[str, bool] = {'gsm8k': False}

    # -- test setup ------------------------------------------------------------

    def add_benchmark(self, name, subsets, ok=True, kind='qa', revision=1, scoring=None):
        self.benchmarks[name] = {'subsets': dict(subsets), 'ok': ok, 'kind': kind, 'revision': revision,
                                 'scoring': scoring or {}}

    def add_scorer(self, name, report_metric='accuracy', revision=1):
        self.scorers[name] = {'report_metric': report_metric, 'revision': revision}

    # -- provider contract -------------------------------------------------------

    def benchmark_entry(self, ref, args, per_benchmark, path):
        kind, name = ref.split(':', 1)
        pb = per_benchmark or {}
        args = copy.deepcopy(args or {})
        errors: List[Dict[str, Any]] = []
        warnings: List[Dict[str, Any]] = []
        if pb.get('extractor_id') and 'filters' in args:
            errors.append(problem('spec.conflicting_fields', 'extractor_id and args.filters both given', path,
                                  fields=['extractor_id', 'args.filters']))
        if pb.get('metrics') is not None and 'metric_list' in args:
            errors.append(problem('spec.conflicting_fields', 'metrics and args.metric_list both given', path,
                                  fields=['metrics', 'args.metric_list']))
        bench = None
        counts = None
        dataset = name
        if kind == 'custom':
            dataset = f'studio_{name}'
            bench = self.benchmarks.get(name)
            if bench is None:
                errors.append(problem('spec.unknown_benchmark', f'{ref} does not exist', path, ref=ref))
            else:
                counts = dict(bench['subsets'])
                if not bench['ok']:
                    errors.append(problem('spec.custom_benchmark_invalid', f'{ref} has data errors', path, ref=ref))
        if pb.get('extractor_id'):
            extractor = self.extractors.get(pb['extractor_id'])
            if extractor is None:
                errors.append(problem('spec.unknown_ref', f"Extractor {pb['extractor_id']} not found", path,
                                      kind='extractor', id=pb['extractor_id']))
            else:
                args['filters'] = {f['name']: dict(f['args']) for f in extractor['filters']}
        scorer = pb.get('scorer') or ((bench or {}).get('scoring') or {}).get('scorer')
        scorer_meta = None
        if scorer:
            scorer_meta = self.scorers.get(scorer)
            if scorer_meta is None:
                errors.append(problem('spec.unknown_ref', f'Scorer {scorer} not found', path, kind='scorer', id=scorer))
        if pb.get('metrics') is not None:
            metrics = list(pb['metrics'])
            if bench is not None and scorer_meta is not None and scorer_meta['report_metric'] not in metrics:
                metrics.append(scorer_meta['report_metric'])
            args['metric_list'] = metrics
        if kind == 'builtin' and scorer_meta is not None:
            from evalscope_studio.runner import builtin

            base = args.get('metric_list') or builtin.default_metric_list(name)
            diag = 'studio_scorer_' + scorer.replace('-', '_')
            args['metric_list'] = [m for m in base if m != diag] + [diag]
            warnings.append({'code': 'spec.scorer_diagnostic', 'message': f'On {ref} the scorer {scorer} is an extra '
                             'diagnostic metric', 'params': {'ref': ref, 'scorer': scorer}})
        return {'dataset': dataset, 'dataset_args': args, 'samples_per_subset': counts, 'errors': errors,
                'warnings': warnings}

    def judge_entry(self, judge, refs):
        warnings = []
        if not judge:
            wanted = [b['scoring']['judge_template_id'] for r in refs if r.startswith('custom:')
                      for b in [self.benchmarks.get(r.split(':', 1)[1]) or {'scoring': {}}]
                      if b['scoring'].get('judge_template_id')]
            if not wanted:
                return {'judge': None, 'model_ref': None, 'errors': [], 'warnings': []}
            judge = {'template_id': wanted[0], 'strategy': 'auto', 'model': None}
        template = self.judges.get(judge['template_id'])
        if template is None:
            return {'judge': None, 'model_ref': None, 'warnings': [], 'errors': [
                problem('spec.unknown_ref', f"Judge template {judge['template_id']} not found",
                        'scoring.judge.template_id', kind='judge', id=judge['template_id'])]}
        errors = []
        model_ref = judge.get('model') or template.get('default_judge_model')
        if not model_ref:
            errors.append(problem('spec.judge_required', 'Choose a judge model (the template has no default)',
                                  'scoring.judge.model'))
        for ref in refs:
            name = ref.split(':', 1)[1]
            if ref.startswith('builtin:') and not self.customizable.get(name, True):
                warnings.append({'code': 'spec.judge_not_customizable',
                                 'message': f'{name} uses its own judge prompt; the template does not apply to it',
                                 'params': {'ref': ref}})
        scale = '\n'.join(f"- {l['label']}: {l['description']}" for l in template['labels'])
        contract = {'prompt_template': template['prompt_template'].replace('{scale}', scale),
                    'score_type': template['score_type'],
                    'score_mapping': {l['label']: l['score'] for l in template['labels']}}
        out = {'strategy': judge.get('strategy') or 'auto', 'contract': contract, 'repeats': template['repeats'],
               'aggregation': template['aggregation'],
               'models': [{'model_id': (model_ref or {}).get('model'), 'generation_config': template['generation_config']}]}
        return {'judge': out, 'model_ref': model_ref, 'errors': errors, 'warnings': warnings}

    def plugins_summary(self, spec):
        benchmarks, scorers = [], []
        per = (spec.get('scoring') or {}).get('per_benchmark') or {}
        for item in spec.get('benchmarks') or []:
            ref = item['ref']
            bench = None
            if ref.startswith('custom:'):
                benchmarks.append(ref.split(':', 1)[1])
                bench = self.benchmarks.get(ref.split(':', 1)[1])
            scorer = (per.get(ref) or {}).get('scorer') or ((bench or {}).get('scoring') or {}).get('scorer')
            if scorer and scorer not in scorers:
                scorers.append(scorer)
        return {'benchmarks': benchmarks, 'scorers': scorers}

    def judge_customizable(self, name):
        return self.customizable.get(name, True)

    def _references(self, spec) -> Dict[str, Dict[str, int]]:
        out = {'benchmarks': {}, 'scorers': {}, 'judges': {}, 'extractors': {}}
        per = (spec.get('scoring') or {}).get('per_benchmark') or {}
        for item in spec.get('benchmarks') or []:
            ref = item['ref']
            pb = per.get(ref) or {}
            bench = self.benchmarks.get(ref.split(':', 1)[1]) if ref.startswith('custom:') else None
            if bench is not None:
                out['benchmarks'][ref.split(':', 1)[1]] = bench['revision']
            if pb.get('extractor_id') in self.extractors:
                out['extractors'][pb['extractor_id']] = self.extractors[pb['extractor_id']]['revision']
            scorer = pb.get('scorer') or ((bench or {}).get('scoring') or {}).get('scorer')
            if scorer in self.scorers:
                out['scorers'][scorer] = self.scorers[scorer]['revision']
        judge = (spec.get('scoring') or {}).get('judge') or {}
        if judge.get('template_id') in self.judges:
            out['judges'][judge['template_id']] = self.judges[judge['template_id']]['revision']
        return out

    def build_snapshot(self, spec, snapshot_dir):
        revisions = self._references(spec)
        os.makedirs(snapshot_dir)
        with open(os.path.join(snapshot_dir, 'manifest.json'), 'w') as f:
            json.dump(revisions, f)
        return revisions

    def library_drift(self, snapshot):
        current = {'benchmarks': {k: v['revision'] for k, v in self.benchmarks.items()},
                   'scorers': {k: v['revision'] for k, v in self.scorers.items()},
                   'judges': {k: v['revision'] for k, v in self.judges.items()},
                   'extractors': {k: v['revision'] for k, v in self.extractors.items()}}
        labels = {'benchmarks': 'benchmark', 'scorers': 'scorer', 'judges': 'judge', 'extractors': 'extractor'}
        out = []
        for kind, label in labels.items():
            for ident, revision in sorted((snapshot or {}).get(kind, {}).items()):
                now = current[kind].get(ident)
                if now != revision:
                    out.append({'kind': label, 'id': ident, 'snapshot_revision': revision, 'current_revision': now})
        return out

    def catalog_entries(self):
        out = []
        for name, bench in sorted(self.benchmarks.items()):
            out.append({'ref': f'custom:{name}', 'name': f'studio_{name}', 'pretty_name': name, 'kind': 'custom',
                        'category': 'llm', 'tags': ['Custom', 'QA'], 'subsets': list(bench['subsets']),
                        'total_samples': sum(bench['subsets'].values()), 'few_shot_num': 0, 'metrics': ['accuracy'],
                        'dataset_id': None, 'cached': True,
                        'requires': ['judge'] if bench['scoring'].get('judge_template_id') else [],
                        'judge_customizable': True, 'description': {'zh': '', 'en': ''}})
        return out

    def custom_benchmark_detail(self, name) -> Optional[Dict[str, Any]]:
        bench = self.benchmarks.get(name)
        return None if bench is None else {'name': name, 'description': 'fake', 'revision': bench['revision']}
