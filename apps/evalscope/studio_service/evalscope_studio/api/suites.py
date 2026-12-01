"""Evaluation suites (api.md §6). Built-ins (``builtin:*``) are read-only and listed first."""

from .. import errors, suites
from ..context import current_ctx
from ..ids import is_builtin
from ..references import used_by
from ..schemas.base import localized
from ..schemas.suites import Suite, SuiteCreate, SuiteList, SuiteUpdate
from ._bp import bp
from ._common import body, no_content, respond


def _stored(req) -> dict:
    return {'name': localized(req.name), 'description': localized(req.description),
            'benchmarks': [b.model_dump(mode='json') for b in req.benchmarks], 'params': dict(req.params)}


@bp.route('/suites', methods=['GET'])
def list_suites():
    ctx = current_ctx()
    user = sorted(ctx.library.suites.list(), key=lambda d: (d.get('created_at') or '', d['id']))
    items = [suites.describe(ctx, d) for d in suites.builtin_suites()]
    items += [suites.describe(ctx, {**d, 'builtin': False}) for d in user]
    return respond({'items': items}, model=SuiteList)


@bp.route('/suites/<suite_id>', methods=['GET'])
def get_suite(suite_id):
    ctx = current_ctx()
    doc = suites.get_suite(ctx, suite_id)
    if doc is None:
        raise errors.not_found('suite', suite_id)
    return respond(suites.describe(ctx, doc), model=Suite)


@bp.route('/suites', methods=['POST'])
def create_suite():
    req = body(SuiteCreate)
    ctx = current_ctx()
    doc = ctx.library.suites.create(_stored(req))
    return respond(suites.describe(ctx, {**doc, 'builtin': False}), 201, model=Suite)


@bp.route('/suites/<suite_id>', methods=['PUT'])
def update_suite(suite_id):
    ctx = current_ctx()
    if is_builtin(suite_id):
        if suites.get_suite(ctx, suite_id) is None:
            raise errors.not_found('suite', suite_id)
        raise errors.builtin_readonly('suite', suite_id)
    ctx.library.suites.require(suite_id)
    req = body(SuiteUpdate)
    doc = ctx.library.suites.update(suite_id, req.revision, _stored(req))
    return respond(suites.describe(ctx, {**doc, 'builtin': False}), model=Suite)


@bp.route('/suites/<suite_id>', methods=['DELETE'])
def delete_suite(suite_id):
    ctx = current_ctx()
    if is_builtin(suite_id):
        if suites.get_suite(ctx, suite_id) is None:
            raise errors.not_found('suite', suite_id)
        raise errors.builtin_readonly('suite', suite_id)
    ctx.library.suites.require(suite_id)
    users = used_by(ctx, 'suite', suite_id)
    if users:
        raise errors.in_use('suite', suite_id, users)
    ctx.library.suites.delete(suite_id)
    return no_content()
