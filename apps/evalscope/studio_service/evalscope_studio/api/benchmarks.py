"""Routes: custom benchmarks (api.md §9)."""

import io
import os
import zipfile

from flask import Blueprint, Response, request, send_file

from .. import _compat as core
from ..benchmarks import store, uploads


def _json():
    return request.get_json(silent=True)


def register_routes(bp: Blueprint) -> None:

    @bp.post('/benchmarks/uploads')
    def benchmark_upload():
        if not (request.mimetype or '').startswith('multipart/form-data'):
            raise core.StudioError(415, 'studio.unsupported_media_type', 'Upload files as multipart/form-data',
                                   {'expected': 'multipart/form-data'})
        limit = core.upload_max_bytes()
        if request.content_length is not None and request.content_length > limit:
            raise core.StudioError(413, 'studio.too_large', f'Upload is larger than {limit} bytes',
                                   {'limit_bytes': limit})
        files = request.files.getlist('file')
        if not files:
            raise core.invalid_request('No file uploaded', [core.detail('file', 'at least one file is required')])
        return uploads.create_upload([(f.filename, f.stream) for f in files]), 201

    @bp.get('/benchmarks/uploads/<upload_id>')
    def benchmark_upload_get(upload_id):
        return uploads.get_upload(upload_id)

    @bp.post('/benchmarks/preview')
    def benchmark_preview():
        return store.preview(core.parse_body(store.PreviewRequest, _json()))

    @bp.get('/benchmarks')
    def benchmark_list():
        kind = request.args.get('kind') or None
        if kind not in (None, 'qa', 'mcq'):
            raise core.invalid_request('kind must be qa or mcq', [core.detail('kind', 'invalid')])
        return {'items': store.list_benchmarks(request.args.get('q') or None, kind)}

    @bp.post('/benchmarks')
    def benchmark_create():
        return store.create_benchmark(core.parse_body(store.BenchmarkCreate, _json())), 201

    @bp.get('/benchmarks/<name>')
    def benchmark_get(name):
        return store.get_benchmark(name)

    @bp.put('/benchmarks/<name>')
    def benchmark_update(name):
        store.bench_dir(name)
        return store.update_benchmark(name, core.parse_body(store.BenchmarkUpdate, _json()))

    @bp.delete('/benchmarks/<name>')
    def benchmark_delete(name):
        store.delete_benchmark(name)
        return Response(status=204)

    @bp.get('/benchmarks/<name>/rows')
    def benchmark_rows(name):
        store.bench_dir(name)
        page, size = core.parse_page(request.args)
        errors_only = core.parse_bool(request.args.get('errors_only'), 'errors_only')
        return store.rows_page(name, request.args.get('subset') or None, errors_only, page, size)

    @bp.get('/benchmarks/<name>/files/<path:file_name>')
    def benchmark_file(name, file_name):
        return send_file(store.source_file(name, file_name), as_attachment=True, download_name=file_name)

    @bp.get('/benchmarks/<name>/export')
    def benchmark_export(name):
        fmt = request.args.get('format') or 'jsonl'
        if fmt != 'jsonl':
            raise core.invalid_request('format must be jsonl', [core.detail('format', 'invalid')])
        data = store.data_dir(name)
        buffer = io.BytesIO()
        with zipfile.ZipFile(buffer, 'w', zipfile.ZIP_DEFLATED) as zf:
            for entry in sorted(os.listdir(data)) if os.path.isdir(data) else []:
                if entry.endswith('.jsonl'):
                    zf.write(os.path.join(data, entry), entry)
        buffer.seek(0)
        return send_file(buffer, mimetype='application/zip', as_attachment=True, download_name=f'{name}.zip')
