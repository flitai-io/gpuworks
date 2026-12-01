"""Studio answer-extraction filters, registered into EvalScope's FILTER_REGISTRY (idempotent)."""

import re
from typing import List

_NUMBER_RE = re.compile(r'^[+]?(-?)[\d,]*\d(?:\.\d+)?$')


def normalize_number(text: str) -> str:
    value = (text or '').strip().rstrip('.。')
    if value.startswith('+'):
        value = value[1:]
    if _NUMBER_RE.match(value):
        value = value.replace(',', '')
    return value


def register_studio_filters() -> None:
    from evalscope.api.filter import Filter
    from evalscope.api.registry import FILTER_REGISTRY, register_filter

    if 'studio_normalize_number' in FILTER_REGISTRY:
        return

    @register_filter('studio_normalize_number')
    class NormalizeNumberFilter(Filter):
        """Drop thousands separators, a leading "+" and a trailing period from a number."""

        def apply(self, instance: List[str]) -> List[str]:
            return [normalize_number(item) for item in instance]
