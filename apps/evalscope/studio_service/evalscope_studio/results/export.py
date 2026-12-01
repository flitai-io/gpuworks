"""CSV exports (api.md §11.4): UTF-8 with BOM, produced row by row."""

import csv
import io
import json
from typing import Any, Iterable, Iterator, List, Optional

from ..plugins.compile_hooks import dataset_name
from . import samples
from .compare import compare
from .reports import TaskContext

BOM = '﻿'
SUMMARY_COLUMNS = ['benchmark', 'subset', 'metric', 'aggregation', 'score', 'num']
SAMPLE_COLUMNS = ['benchmark', 'subset', 'index', 'sample_id', 'input', 'output', 'extracted', 'reference',
                  'main_metric', 'main_value', 'status', 'explanation']


def _cell(value: Any) -> Any:
    if value is None:
        return ''
    if isinstance(value, (dict, list)):
        return json.dumps(value, ensure_ascii=False)
    return value


def csv_lines(rows: Iterable[List[Any]]) -> Iterator[str]:
    buffer = io.StringIO()
    writer = csv.writer(buffer, lineterminator='\r\n')
    yield BOM
    for row in rows:
        writer.writerow([_cell(v) for v in row])
        yield buffer.getvalue()
        buffer.seek(0)
        buffer.truncate()


def summary_rows(task_id: str) -> Iterator[List[Any]]:
    ctx = TaskContext(task_id)
    yield SUMMARY_COLUMNS
    for ref in ctx.refs:
        report = ctx.report(dataset_name(ref))
        for metric in (report or {}).get('metrics') or []:
            identity = metric['identity']
            dims = sorted((identity.get('dimensions') or {}).items())
            name = identity['name'] + ''.join(f'[{k}={v}]' for k, v in dims)
            yield [ref, '', name, identity.get('aggregation'), metric.get('score'), metric.get('num')]
            for cat in metric.get('categories') or []:
                for sub in cat.get('subsets') or []:
                    if not sub.get('is_aggregate'):
                        yield [ref, sub['name'], name, identity.get('aggregation'), sub.get('score'), sub.get('num')]


def sample_rows(task_id: str, benchmark: Optional[str], subset: Optional[str], only_wrong: bool) -> Iterator[List[Any]]:
    items, _ = samples.filtered(task_id, benchmark, subset=subset, only_wrong=only_wrong)
    row_keys: List[str] = []
    for it in items:
        row_keys.extend(k for k in (it['source_row'] or {}) if k not in row_keys)
    yield SAMPLE_COLUMNS + ['row.' + k for k in row_keys]
    for it in items:
        prompt = '\n\n'.join(f'[{m["role"]}] {m["content"]}' for m in it['input_messages'])
        score = it['score']
        source = it['source_row'] or {}
        yield ([it['benchmark'], it['subset'], it['index'], it['sample_id'], prompt, it['output'], it['extracted'],
                it['reference'], score['main_name'], score['main_value'], score['status'], score['explanation']]
               + [source.get(k) for k in row_keys])


def compare_rows(task_ids: List[str]) -> Iterator[List[Any]]:
    result = compare(task_ids)
    yield ['benchmark', 'subset', 'metric'] + task_ids
    yield ['', '', 'task'] + [f'{t["name"] or t["task_id"]} ({t["model_label"]})' for t in result['tasks']]
    for row in result['rows']:
        yield [row['ref'], '', row['metric']] + [c['score'] for c in row['cells']]
        for sub in row['subsets']:
            yield [row['ref'], sub['name'], row['metric']] + [c['score'] for c in sub['cells']]
