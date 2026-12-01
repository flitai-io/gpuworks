"""Question preview and input-length statistics (api.md §14); the work is in :mod:`..preview.service`."""

from flask import request

from .. import errors
from ..context import current_ctx
from ..preview import service
from ..preview.schemas import LengthReport, LengthsRequest, PreviewCreate, PreviewJob, PreviewSamplePage, PreviewSet
from ._bp import bp
from ._common import body, page_params, query_int, respond

ORDERS = ('index', 'random', 'longest')


@bp.route('/preview', methods=['POST'])
def create_preview():
    req = body(PreviewCreate)
    data = service.create(current_ctx(), req.spec.model_dump(mode='json'), req.download)
    return respond(data, model=PreviewSet)


@bp.route('/preview/<set_id>', methods=['GET'])
def get_preview(set_id):
    return respond(service.get(current_ctx(), set_id), model=PreviewSet)


@bp.route('/preview/<set_id>/samples', methods=['GET'])
def preview_samples(set_id):
    page, size = page_params(max_size=100, default_size=10)
    order = request.args.get('order') or 'index'
    if order not in ORDERS:
        raise errors.invalid_request('order must be index, random or longest',
                                     [errors.detail('order', 'expected index|random|longest')])
    data = service.samples(current_ctx(), set_id, unit=request.args.get('unit') or None,
                           subset=request.args.get('subset') or None, q=request.args.get('q') or None, order=order,
                           seed=query_int('seed', None, minimum=0), page=page, size=size,
                           lengths=request.args.get('lengths') or None)
    return respond(data, model=PreviewSamplePage)


@bp.route('/preview/<set_id>/lengths', methods=['POST'])
def start_lengths(set_id):
    req = body(LengthsRequest, optional=True)
    data = service.start_lengths(current_ctx(), set_id, req.model_dump(mode='json'), req.model_fields_set)
    return respond(data, model=LengthReport)


@bp.route('/preview/<set_id>/lengths/<key>', methods=['GET'])
def get_lengths(set_id, key):
    data = service.lengths_view(current_ctx(), set_id, key,
                                context_length=query_int('context_length', None, minimum=1),
                                max_tokens=query_int('max_tokens', None, minimum=1),
                                bins=query_int('bins', 30, minimum=5, maximum=100),
                                unit=request.args.get('unit') or None, subset=request.args.get('subset') or None)
    return respond(data, model=LengthReport)


@bp.route('/preview/jobs/<job_id>', methods=['GET'])
def get_preview_job(job_id):
    return respond(service.get_job(current_ctx(), job_id), model=PreviewJob)


@bp.route('/preview/jobs/<job_id>/cancel', methods=['POST'])
def cancel_preview_job(job_id):
    return respond(service.cancel_job(current_ctx(), job_id), model=PreviewJob)
