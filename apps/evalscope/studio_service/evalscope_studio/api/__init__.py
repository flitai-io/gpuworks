"""HTTP API of Eval Studio, one module per resource (api.md is the contract).

Modules starting with ``_`` are infrastructure; every other module is imported by
:func:`._bp.load_routes` and registers its routes on :data:`._bp.bp`.
"""
