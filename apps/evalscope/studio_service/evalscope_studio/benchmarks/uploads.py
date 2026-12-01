"""Staged uploads for custom benchmarks (``<library>/.uploads/<upload_id>/``, 2 hours)."""

import os
import re
import shutil
import tempfile
import time
from datetime import datetime, timedelta
from typing import Any, BinaryIO, Dict, List, Tuple

from .. import _compat as core
from .mapping import suggest_mapping
from .readers import ColumnStats, FileProblem, data_format, iter_rows

UPLOAD_TTL_S = 2 * 3600
UPLOAD_ID_RE = re.compile(r'^up_[a-z2-7]{10}$')
MAX_FILE_ERRORS = 50
_last_cleanup = [0.0]


def uploads_root() -> str:
    path = os.path.join(core.library_dir(), '.uploads')
    os.makedirs(path, exist_ok=True)
    return path


def clean_file_name(name: str) -> str:
    base = (name or '').replace('\\', '/').rsplit('/', 1)[-1].strip()
    if not base or base.startswith('.') or len(base) > 128 or any(c in base for c in '\0:'):
        raise core.StudioError(400, 'benchmark.unsupported_file', f'Unsupported file name: {name!r}', {'name': name})
    return base


def inspect_file(path: str, name: str) -> Tuple[Dict[str, Any], List[Dict[str, Any]]]:
    """File summary + its good rows (for column inference); FileProblem bubbles up."""
    fmt = data_format(name)
    rows, errors = [], []
    count = 0
    for line, row, error in iter_rows(path, fmt):
        if error is not None:
            if len(errors) < MAX_FILE_ERRORS:
                errors.append({'file': name, 'line': line, 'message': error})
            continue
        count += 1
        rows.append(row)
    if count == 0 and not errors:
        raise FileProblem('benchmark.empty_file', 'file has no rows')
    return {'name': name, 'size_bytes': os.path.getsize(path), 'rows': count, 'format': fmt, 'errors': errors}, rows


def _problem(exc: FileProblem, name: str) -> core.StudioError:
    return core.StudioError(400, exc.code, f'{name}: {exc.message}', {'name': name})


def _collect(staging: str, incoming: List[Tuple[str, BinaryIO]]) -> List[str]:
    """Write uploads (expanding archives) into ``staging/files``; returns the data file names."""
    from evalscope.service.utils import archives
    files_dir = os.path.join(staging, 'files')
    os.makedirs(files_dir, exist_ok=True)
    names: List[str] = []

    def add(name: str, src_path: str):
        if name in names:
            raise core.StudioError(400, 'benchmark.unsupported_file', f'Two files are named {name}', {'name': name})
        os.replace(src_path, os.path.join(files_dir, name))
        names.append(name)

    for raw_name, stream in incoming:
        name = clean_file_name(raw_name)
        tmp = os.path.join(staging, 'incoming-' + str(len(os.listdir(staging))))
        with open(tmp, 'wb') as out:
            shutil.copyfileobj(stream, out, 1024 * 1024)
        if archives.archive_kind(name):
            unpack = tempfile.mkdtemp(prefix='unpack-', dir=staging)
            try:
                members = archives.extract_archive(tmp, name, unpack)
            except archives.ArchiveError as exc:
                raise core.StudioError(400, 'benchmark.unsafe_archive', str(exc), {'name': name}) from None
            data = [m for m in members if data_format(m) and not m.rsplit('/', 1)[-1].startswith('.')]
            if not data:
                raise core.StudioError(400, 'benchmark.unsupported_file',
                                       f'{name} holds no .jsonl/.csv/.tsv/.json file', {'name': name})
            for member in data:
                add(clean_file_name(member), os.path.join(unpack, *member.split('/')))
            os.unlink(tmp)
        elif data_format(name):
            add(name, tmp)
        else:
            raise core.StudioError(400, 'benchmark.unsupported_file',
                                   f'Unsupported file type: {name} (use .jsonl, .csv, .tsv, .json or an archive)',
                                   {'name': name})
    if not names:
        raise core.invalid_request('No file uploaded', [core.detail('file', 'at least one file is required')])
    return names


def describe_files(files_dir: str, names: List[str]) -> Dict[str, Any]:
    """Per-file summaries, union of columns and a suggested mapping."""
    stats = ColumnStats()
    summaries = []
    for name in names:
        try:
            summary, rows = inspect_file(os.path.join(files_dir, name), name)
        except FileProblem as exc:
            raise _problem(exc, name) from None
        for row in rows:
            stats.add(row)
        summaries.append(summary)
    columns = stats.result()
    return {'files': summaries, 'columns': columns, 'suggested': suggest_mapping(columns)}


def create_upload(incoming: List[Tuple[str, BinaryIO]]) -> Dict[str, Any]:
    cleanup_expired()
    upload_id = core.new_id('up_')
    final = os.path.join(uploads_root(), upload_id)
    staging = tempfile.mkdtemp(prefix='.staging-', dir=uploads_root())
    try:
        names = _collect(staging, incoming)
        info = describe_files(os.path.join(staging, 'files'), names)
        expires = datetime.now().astimezone() + timedelta(seconds=UPLOAD_TTL_S)
        meta = {'upload_id': upload_id, 'file_names': names, 'created_at': core.now_iso(),
                'expires_at': expires.isoformat(timespec='seconds')}
        core.write_json_atomic(os.path.join(staging, 'meta.json'), meta)
        for entry in os.listdir(staging):
            leftover = os.path.join(staging, entry)
            if entry in ('files', 'meta.json'):
                continue
            if os.path.isdir(leftover):
                shutil.rmtree(leftover, ignore_errors=True)
            else:
                os.unlink(leftover)
        os.replace(staging, final)
    except BaseException:
        shutil.rmtree(staging, ignore_errors=True)
        raise
    return {'upload_id': upload_id, **info, 'expires_at': meta['expires_at']}


def _upload_dir(upload_id: str) -> str:
    if not UPLOAD_ID_RE.match(upload_id or ''):
        raise core.not_found('upload', upload_id)
    path = os.path.join(uploads_root(), upload_id)
    meta = core.read_json(os.path.join(path, 'meta.json'))
    if not isinstance(meta, dict):
        raise core.not_found('upload', upload_id)
    if _expired(meta):
        shutil.rmtree(path, ignore_errors=True)
        raise core.StudioError(400, 'benchmark.upload_expired', f'Upload {upload_id} has expired; upload again',
                               {'upload_id': upload_id})
    return path


def _expired(meta: Dict[str, Any]) -> bool:
    try:
        return datetime.fromisoformat(meta['expires_at']) < datetime.now().astimezone()
    except (KeyError, ValueError):
        return True


def get_upload(upload_id: str) -> Dict[str, Any]:
    path = _upload_dir(upload_id)
    meta = core.read_json(os.path.join(path, 'meta.json'))
    info = describe_files(os.path.join(path, 'files'), meta['file_names'])
    return {'upload_id': upload_id, **info, 'expires_at': meta['expires_at']}


def upload_files(upload_id: str) -> List[Tuple[str, str]]:
    """``[(name, path)]`` of a live upload; raises not_found / upload_expired."""
    path = _upload_dir(upload_id)
    meta = core.read_json(os.path.join(path, 'meta.json'))
    return [(n, os.path.join(path, 'files', n)) for n in meta['file_names']]


def discard_upload(upload_id: str) -> None:
    if UPLOAD_ID_RE.match(upload_id or ''):
        shutil.rmtree(os.path.join(uploads_root(), upload_id), ignore_errors=True)


def cleanup_expired(force: bool = False) -> int:
    """Remove expired uploads and stale staging dirs (at most once a minute unless forced)."""
    now = time.time()
    if not force and now - _last_cleanup[0] < 60:
        return 0
    _last_cleanup[0] = now
    removed = 0
    root = uploads_root()
    for entry in os.listdir(root):
        path = os.path.join(root, entry)
        if entry.startswith('.staging-'):
            stale = now - os.path.getmtime(path) > UPLOAD_TTL_S
        else:
            meta = core.read_json(os.path.join(path, 'meta.json')) if os.path.isdir(path) else None
            stale = not isinstance(meta, dict) or _expired(meta)
        if stale:
            shutil.rmtree(path, ignore_errors=True)
            removed += 1
    return removed
