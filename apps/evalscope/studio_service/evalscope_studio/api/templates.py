"""Templates and drafts (api.md §7). Saving always compiles; errors are reported, never blocking."""

from typing import Any, Dict, Optional

from flask import request

from ..context import current_ctx
from ..runner.compile import compile_spec
from ..schemas.common import model_label
from ..schemas.templates import Template, TemplateCreate, TemplatePage, TemplateUpdate
from ._bp import bp
from ..errors import invalid_request
from ._common import body, no_content, page_params, paginate, respond

COPY_SUFFIX = ' (副本)'


def stored_template(kind: str, name: str, description: str, spec: Dict[str, Any],
                    batch: Optional[Dict[str, Any]]) -> Dict[str, Any]:
    doc = {'kind': kind, 'name': name, 'description': description, 'spec': spec}
    if batch is not None:
        doc['batch'] = batch
    return doc


def full(ctx, doc: Dict[str, Any]) -> Dict[str, Any]:
    compiled = compile_spec(ctx, doc['spec'], check_offline=False)
    return {**{k: doc.get(k) for k in ('id', 'kind', 'name', 'description', 'spec', 'created_at', 'updated_at',
                                       'revision')},
            'batch': doc.get('batch'), 'compile_errors': compiled.errors}


def summary(doc: Dict[str, Any]) -> Dict[str, Any]:
    spec = doc.get('spec') or {}
    return {'id': doc['id'], 'kind': doc['kind'], 'name': doc['name'], 'description': doc.get('description') or '',
            'model_label': model_label(spec.get('model')),
            'benchmark_refs': [b.get('ref') for b in spec.get('benchmarks') or []],
            'has_batch': bool(doc.get('batch')), 'created_at': doc['created_at'], 'updated_at': doc['updated_at'],
            'revision': doc['revision']}


def create_draft(ctx, name: str, spec: Dict[str, Any], batch: Optional[Dict[str, Any]] = None) -> Dict[str, Any]:
    """Used by ``POST /tasks`` (start=false) and ``POST /tasks/{id}/clone``."""
    return ctx.library.templates.create(stored_template('draft', name, '', spec, batch))


@bp.route('/templates', methods=['GET'])
def list_templates():
    kind = request.args.get('kind') or None
    if kind not in (None, 'template', 'draft'):
        raise invalid_request('kind must be template or draft')
    q = (request.args.get('q') or '').strip().lower()
    page, size = page_params()
    docs = current_ctx().library.templates.list()
    if kind:
        docs = [d for d in docs if d.get('kind') == kind]
    if q:
        docs = [d for d in docs if q in d.get('name', '').lower() or q in (d.get('description') or '').lower()]
    docs.sort(key=lambda d: (d.get('updated_at') or '', d['id']), reverse=True)
    return respond(paginate([summary(d) for d in docs], page, size), model=TemplatePage)


@bp.route('/templates', methods=['POST'])
def create_template():
    req = body(TemplateCreate)
    ctx = current_ctx()
    doc = ctx.library.templates.create(stored_template(
        req.kind, req.name, req.description, req.spec.model_dump(mode='json'),
        req.batch.model_dump(mode='json') if req.batch else None))
    return respond(full(ctx, doc), 201, model=Template)


@bp.route('/templates/<template_id>', methods=['GET'])
def get_template(template_id):
    ctx = current_ctx()
    return respond(full(ctx, ctx.library.templates.require(template_id)), model=Template)


@bp.route('/templates/<template_id>', methods=['PUT'])
def update_template(template_id):
    ctx = current_ctx()
    ctx.library.templates.require(template_id)
    req = body(TemplateUpdate)
    doc = ctx.library.templates.update(template_id, req.revision, stored_template(
        req.kind, req.name, req.description, req.spec.model_dump(mode='json'),
        req.batch.model_dump(mode='json') if req.batch else None))
    return respond(full(ctx, doc), model=Template)


@bp.route('/templates/<template_id>', methods=['DELETE'])
def delete_template(template_id):
    current_ctx().library.templates.delete(template_id)
    return no_content()


@bp.route('/templates/<template_id>/duplicate', methods=['POST'])
def duplicate_template(template_id):
    ctx = current_ctx()
    src = ctx.library.templates.require(template_id)
    doc = ctx.library.templates.create(stored_template(src['kind'], src['name'] + COPY_SUFFIX,
                                                       src.get('description') or '', src['spec'], src.get('batch')))
    return respond(full(ctx, doc), 201, model=Template)
