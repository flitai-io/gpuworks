"""Reading user data files (jsonl/csv/tsv/json array) row by row, with per-line errors."""

import csv
import json
import os
from typing import Any, Dict, Iterator, List, Optional, Tuple

DATA_FORMATS = {'.jsonl': 'jsonl', '.csv': 'csv', '.tsv': 'tsv', '.json': 'json'}
MAX_EXAMPLES = 3
MAX_EXAMPLE_CHARS = 200

csv.field_size_limit(64 * 1024 * 1024)


class FileProblem(Exception):
    """The whole file is unusable (encoding, empty, not a table)."""

    def __init__(self, code: str, message: str):
        super().__init__(message)
        self.code = code
        self.message = message


def data_format(name: str) -> Optional[str]:
    return DATA_FORMATS.get(os.path.splitext(name)[1].lower())


def iter_rows(path: str, fmt: Optional[str] = None) -> Iterator[Tuple[int, Optional[Dict[str, Any]], Optional[str]]]:
    """Yield ``(line, row, error)``; exactly one of ``row``/``error`` is set.

    Raises :class:`FileProblem` when the file as a whole cannot be read (not UTF-8, empty,
    JSON that is not an array of objects).
    """
    fmt = fmt or data_format(path)
    try:
        with open(path, 'rb') as f:
            raw = f.read()
        text = raw.decode('utf-8-sig')
    except UnicodeDecodeError as exc:
        raise FileProblem('benchmark.bad_encoding',
                          f'file is not UTF-8 text: {exc.reason} at byte {exc.start}') from None
    if not text.strip():
        raise FileProblem('benchmark.empty_file', 'file is empty')
    if fmt == 'jsonl':
        yield from _jsonl_rows(text)
    elif fmt in ('csv', 'tsv'):
        yield from _csv_rows(text, '\t' if fmt == 'tsv' else ',')
    elif fmt == 'json':
        yield from _json_array_rows(text)
    else:
        raise FileProblem('benchmark.unsupported_file', f'unsupported file type: {os.path.basename(path)}')


def _jsonl_rows(text: str):
    for number, line in enumerate(text.splitlines(), start=1):
        stripped = line.strip()
        if not stripped:
            continue
        try:
            value = json.loads(stripped)
        except json.JSONDecodeError as exc:
            yield number, None, f'invalid JSON: {exc.msg} (column {exc.colno})'
            continue
        if not isinstance(value, dict):
            yield number, None, f'expected a JSON object, got {type(value).__name__}'
            continue
        yield number, value, None


def _csv_rows(text: str, delimiter: str):
    reader = csv.DictReader(text.splitlines(keepends=True), delimiter=delimiter)
    try:
        if not reader.fieldnames:
            raise FileProblem('benchmark.empty_file', 'file has no header row')
        names = [n.strip() if isinstance(n, str) else n for n in reader.fieldnames]
        if len(set(names)) != len(names) or any(not n for n in names):
            raise FileProblem('benchmark.unsupported_file', 'header has empty or repeated column names')
        reader.fieldnames = names
        for row in reader:
            if None in row:
                yield reader.line_num, None, 'row has more cells than the header'
                continue
            yield reader.line_num, {k: ('' if v is None else v) for k, v in row.items()}, None
    except csv.Error as exc:
        yield reader.line_num, None, f'invalid CSV: {exc}'


def _json_array_rows(text: str):
    try:
        value = json.loads(text)
    except json.JSONDecodeError as exc:
        raise FileProblem('benchmark.unsupported_file', f'invalid JSON: {exc.msg} (line {exc.lineno})') from None
    if not isinstance(value, list):
        raise FileProblem('benchmark.unsupported_file', 'a .json file must hold a top-level array of objects')
    for number, item in enumerate(value, start=1):
        if isinstance(item, dict):
            yield number, item, None
        else:
            yield number, None, f'item {number}: expected a JSON object, got {type(item).__name__}'


def _type_name(value: Any) -> str:
    if value is None:
        return 'null'
    if isinstance(value, bool):
        return 'boolean'
    if isinstance(value, (int, float)):
        return 'number'
    if isinstance(value, str):
        return 'string'
    if isinstance(value, list):
        return 'list'
    return 'object'


def _example(value: Any) -> Any:
    if isinstance(value, str):
        return value[:MAX_EXAMPLE_CHARS]
    text = json.dumps(value, ensure_ascii=False)
    return value if len(text) <= MAX_EXAMPLE_CHARS else text[:MAX_EXAMPLE_CHARS]


class ColumnStats:
    """Column inference over every row of every file (union of columns, in first-seen order)."""

    def __init__(self):
        self.columns: Dict[str, Dict[str, Any]] = {}

    def add(self, row: Dict[str, Any]) -> None:
        for key, value in row.items():
            col = self.columns.setdefault(key, {'types': [], 'non_empty': 0, 'examples': [], 'values': set()})
            kind = _type_name(value)
            if kind not in col['types'] and kind != 'null':
                col['types'].append(kind)
            if value not in (None, '', [], {}):
                col['non_empty'] += 1
                if len(col['examples']) < MAX_EXAMPLES and _example(value) not in col['examples']:
                    col['examples'].append(_example(value))
            if col['values'] is not None and isinstance(value, (str, int, float, bool)):
                col['values'].add(value)
                if len(col['values']) > 64:
                    col['values'] = None

    def result(self) -> List[Dict[str, Any]]:
        out = []
        for name, col in self.columns.items():
            item = {'name': name, 'types': col['types'] or ['null'], 'non_empty': col['non_empty'],
                    'examples': col['examples']}
            # A small set of repeating values looks like a category (a subset column candidate).
            if col['values'] and len(col['values']) < col['non_empty']:
                item['distinct'] = len(col['values'])
            out.append(item)
        return out
