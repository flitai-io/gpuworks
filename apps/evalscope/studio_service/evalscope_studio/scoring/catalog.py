"""Catalogs of built-in metrics and answer-extraction filters (api.md §4 ``/catalog/metrics``, ``/catalog/filters``)."""

from typing import Any, Dict, List, Optional


def _d(zh: str, en: str) -> Dict[str, str]:
    return {'zh': zh, 'en': en}


# Metrics a studio benchmark can put in ``metric_list``. Names and args come from EvalScope's
# METRIC_REGISTRY (``metrics/nlp/metrics.py``); BLEU/Rouge are computed by the studio QA adapter with
# ``general_qa_vqa_metrics.calculate_metric_score`` like general_qa does.
METRICS: List[Dict[str, Any]] = [
    {'name': 'accuracy', 'aliases': ['acc'], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [{'name': 'allow_inclusion', 'type': 'bool', 'default': False},
              {'name': 'numeric', 'type': 'bool', 'default': False}],
     'applies_to': ['qa', 'mcq'],
     'description': _d('抽取结果与参考答案完全一致记 1', '1 when the extracted answer equals the reference')},
    {'name': 'exact_match', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [], 'applies_to': ['qa'],
     'description': _d('规范化（小写、去标点与冠词）后完全一致记 1', '1 when equal after normalisation')},
    {'name': 'math_acc', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [], 'applies_to': ['qa'],
     'description': _d('数学答案等价（数值、分数、LaTeX 表达式）记 1', '1 when the math answer is equivalent')},
    {'name': 'anls', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [], 'applies_to': ['qa'],
     'description': _d('基于编辑距离的相似度（ANLS）', 'Normalised Levenshtein similarity (ANLS)')},
    {'name': 'multi_choice_acc', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [], 'applies_to': ['mcq'],
     'description': _d('选项集合的部分得分（选错任一项记 0）', 'Partial credit over the selected options')},
    {'name': 'BLEU', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1], 'args': [],
     'applies_to': ['qa'], 'description': _d('n-gram 重合度（参考答案为长文本时）', 'n-gram overlap')},
    {'name': 'Rouge', 'aliases': [], 'kind': 'quality', 'direction': 'higher_is_better', 'range': [0, 1],
     'args': [], 'applies_to': ['qa'],
     'description': _d('Rouge-1/2/L（主值为 Rouge-L 召回）', 'Rouge-1/2/L (Rouge-L recall is the main value)')},
]

# Report metric names a Python scorer may use: all are in EvalScope's semantic catalog
# (``metrics/semantics/catalog.py``), so they are not demoted to diagnostics.
REPORT_NAME_CANDIDATES = ['accuracy', 'normalized_score', 'judge_score', 'contains_any', 'contains_all',
                          'precision', 'recall', 'f1']

STUDIO_FILTERS = {
    'studio_normalize_number': {
        'args': [],
        'description': _d('规整数字：去千分位逗号、正号与末尾句点（如 "1,234." → "1234"）',
                          'Normalise a number: drop thousands separators, "+" and a trailing period'),
    },
}

FILTERS: List[Dict[str, Any]] = [
    {'name': 'regex', 'args': [{'name': 'regex_pattern', 'type': 'string', 'required': True},
                               {'name': 'group_select', 'type': 'int', 'default': 0},
                               {'name': 'fallback', 'type': 'string', 'default': '[invalid]'}],
     'description': _d('用正则抽取第 group_select 个匹配（负数从后往前）', 'Regex match, pick one occurrence')},
    {'name': 'remove_until', 'args': [{'name': 'delimiter', 'type': 'string', 'required': True}],
     'description': _d('删除分隔符及之前的内容（如 </think>）', 'Drop everything up to the delimiter')},
    {'name': 'remove_whitespace', 'args': [],
     'description': _d('去掉开头的空白', 'Strip leading whitespace')},
    {'name': 'take_first', 'args': [], 'description': _d('多次采样时取第一个', 'First of several generations')},
    {'name': 'take_first_k', 'args': [{'name': 'k', 'type': 'int', 'required': True}],
     'description': _d('多次采样时取前 k 个', 'First k of several generations')},
    {'name': 'majority_vote', 'args': [], 'description': _d('多次采样时取出现最多的答案', 'Most frequent answer')},
] + [{'name': name, **spec} for name, spec in STUDIO_FILTERS.items()]

FILTER_NAMES = {f['name'] for f in FILTERS}


def canonical(name: str) -> str:
    """Canonical metric name as EvalScope reports it (``acc`` -> ``accuracy``, ``f1_score`` -> ``f1``)."""
    try:
        from evalscope.metrics.semantics.legacy_identity import canonical_metric_list_name
        return canonical_metric_list_name(name, 'studio') or name
    except Exception:  # noqa: BLE001 -- best effort, the name itself is a fine fallback
        return name


def report_names() -> List[str]:
    try:
        from evalscope.metrics.semantics.catalog import METRIC_DEFINITIONS
    except ImportError:
        return list(REPORT_NAME_CANDIDATES)
    return [n for n in REPORT_NAME_CANDIDATES if n in METRIC_DEFINITIONS]


def metric_items() -> List[Dict[str, Any]]:
    try:
        from evalscope.api.registry import METRIC_REGISTRY
        import evalscope.metrics  # noqa: F401 -- registers the built-in metrics
        registered = set(METRIC_REGISTRY.keys())
    except ImportError:
        registered = None
    return [m for m in METRICS if registered is None or m['name'] in ('BLEU', 'Rouge') or m['name'] in registered]


def metric_catalog() -> Dict[str, Any]:
    return {'items': metric_items(), 'report_names': report_names()}


def filter_catalog() -> Dict[str, Any]:
    return {'items': FILTERS}


def find_metric(name: str) -> Optional[Dict[str, Any]]:
    for item in METRICS:
        if item['name'] == name or name in item['aliases']:
            return item
    return None
