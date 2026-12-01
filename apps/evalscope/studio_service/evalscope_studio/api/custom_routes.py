"""Mounting the custom-benchmark, scoring and results routes on the studio API blueprint."""

from flask import Blueprint

from . import benchmarks, results, scoring, structured


def register_custom_routes(bp: Blueprint) -> None:
    """Add api.md §4 (metrics/filters), §9, §10 and §11 routes to ``bp`` (prefix ``/api/v1/studio``)."""
    benchmarks.register_routes(bp)
    scoring.register_routes(bp)
    results.register_routes(bp)
    structured.register_routes(bp)
