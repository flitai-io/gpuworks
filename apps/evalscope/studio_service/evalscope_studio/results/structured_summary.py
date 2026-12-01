"""``GET /tasks/{id}/structured?benchmark=``: modes and error categories of a structured or tool-call
benchmark, counted from the per-sample ``score.metadata["structured"]`` (api.md §13)."""

from typing import Any, Dict, List

from . import samples

MAX_REASONS = 5


def summary(task_id: str, benchmark: str) -> Dict[str, Any]:
    ctx, subsets = samples.resolve(task_id, benchmark)
    items: List[Dict[str, Any]] = []
    for name in subsets:
        items.extend(samples.load_items(ctx, benchmark, name))
    checks = [(it['score']['metadata'] or {}).get('structured') for it in items]
    checks = [c for c in checks if isinstance(c, dict)]
    kind = checks[0].get('kind') if checks else None
    modes: Dict[str, int] = {}
    categories: Dict[str, int] = {}
    reasons: List[str] = []
    passed = failed = parse_failures = 0
    for check in checks:
        mode = check.get('mode') or 'prompt'
        modes[mode] = modes.get(mode, 0) + 1
        if check.get('ok') is True:
            passed += 1
        elif check.get('ok') is False:
            failed += 1
        category = check.get('category')
        if category and check.get('ok') is not True:
            categories[category] = categories.get(category, 0) + 1
        if check.get('kind') == 'json' and check.get('parse_error') and check.get('parsed') is None:
            parse_failures += 1
        reason = check.get('fallback_reason')
        if reason and reason not in reasons and len(reasons) < MAX_REASONS:
            reasons.append(reason)
    return {'task_id': task_id, 'benchmark': benchmark, 'kind': kind, 'total': len(items),
            'checked': len(checks), 'passed': passed, 'failed': failed, 'parse_failures': parse_failures,
            'modes': modes, 'categories': dict(sorted(categories.items(), key=lambda kv: -kv[1])),
            'fallback_reasons': reasons}
