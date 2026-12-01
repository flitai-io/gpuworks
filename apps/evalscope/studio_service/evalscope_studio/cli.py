"""``evalscope-studio``: ``serve`` (``evalscope service`` plus Eval Studio) and the offline tools.

    evalscope-studio serve --host 0.0.0.0 --port 9000 --outputs /data/outputs
    evalscope-studio prepare-offline --suite quick-checkup sciq -o /out/evalscope-datasets.tar.gz
    evalscope-studio bundle-datasets --lock datasets-bundled.lock.json --out /opt/evalscope/datasets-bundled

``serve`` does what ``evalscope.service.app.run_service`` does (spawn start method, ``create_app``,
``app.run``) and mounts the studio. ``--outputs`` also becomes ``EVALSCOPE_OUTPUT_DIR`` before
EvalScope is imported, so the classic endpoints (task list, log, stop, reports) and the studio
agree on one outputs root. ``evalscope service`` keeps working unchanged (classic UI only).
Before the app starts, the datasets baked into the image are seeded into the dataset cache
(:mod:`.offline.bundle`).
"""

import argparse
import json
import logging
import multiprocessing
import os
import sys


def _serve(args) -> int:
    if args.outputs:
        outputs = os.path.abspath(args.outputs)
        os.makedirs(outputs, exist_ok=True)
        configured = os.environ.get('EVALSCOPE_OUTPUT_DIR')
        if configured and os.path.abspath(configured) != outputs:
            print(f'evalscope-studio: --outputs {outputs} overrides EVALSCOPE_OUTPUT_DIR={configured}', file=sys.stderr)
        os.environ['EVALSCOPE_OUTPUT_DIR'] = outputs
    multiprocessing.set_start_method('spawn', force=True)
    logging.basicConfig(level=logging.INFO, format='%(asctime)s - %(name)s - %(levelname)s: %(message)s')

    from .app import create_studio_app
    from .offline import bundle

    try:
        bundle.seed()
    except Exception:  # noqa: BLE001 - the service must start even when seeding breaks
        logging.getLogger(__name__).exception('Seeding the bundled datasets failed')
    app = create_studio_app(outputs=args.outputs)
    display_host = args.host if args.host != '0.0.0.0' else '127.0.0.1'
    base = app.extensions['evalscope_studio'].settings.base_path
    print(f'\n  Eval Studio: http://{display_host}:{args.port}{base}/studio/'
          f'\n  Classic UI:  http://{display_host}:{args.port}{base}/dashboard\n', flush=True)
    app.run(host=args.host, port=args.port, debug=args.debug, threaded=True, use_reloader=False)
    return 0


def run_service(host='0.0.0.0', port=9000, debug=False, outputs=None) -> int:
    """Entry for `evalscope service` in our image: EVALSCOPE_SERVICE_RUNNER points
    the patched service here (patch 0006), so the app catalog can keep the plain
    `evalscope service` command that upstream images also understand."""
    return _serve(argparse.Namespace(host=host, port=int(port), debug=bool(debug), outputs=outputs))


def _prepare_offline(args) -> int:
    from .offline import prepare as p

    try:
        names = p.resolve(args.benchmarks, args.suite)
        report = p.prepare(names, args.output, include_bundled=args.include_bundled, cache_dir=args.cache_dir,
                           progress=lambda m: print(m, file=sys.stderr, flush=True))
    except p.PrepareError as exc:
        print(f'evalscope-studio prepare-offline: {exc}', file=sys.stderr)
        return 2
    print(json.dumps(report.to_dict(), indent=2) if args.json else p.format_report(report))
    if args.strict and report.by_status(p.UNSUPPORTED):
        return 1
    return 0 if report.ok else 1


def _bundle_datasets(args) -> int:
    from .offline import build

    try:
        manifest = build.build_bundle(args.lock, args.out, source=args.source, write_lock_benchmarks=args.write_lock)
    except build.BundleError as exc:
        print(f'evalscope-studio bundle-datasets: {exc}', file=sys.stderr)
        return 1
    total = sum(d['size_bytes'] for d in manifest['datasets'].values())
    for dataset_id, d in sorted(manifest['datasets'].items()):
        dropped = f'  (left out: {", ".join(d["dropped"])})' if d.get('dropped') else ''
        print(f'{dataset_id:<32} {d["files"]:>3} files {d["size_bytes"] / 1e6:7.2f} MB{dropped}')
    print(f'{len(manifest["benchmarks"])} benchmarks, {len(manifest["datasets"])} datasets, '
          f'{total / 1e6:.2f} MB in {args.out}')
    return 0


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(prog='evalscope-studio', description='EvalScope service with Eval Studio')
    sub = parser.add_subparsers(dest='command', required=True)
    serve = sub.add_parser('serve', help='run the EvalScope service with Eval Studio mounted')
    serve.add_argument('--host', default='0.0.0.0')
    serve.add_argument('--port', type=int, default=9000)
    serve.add_argument('--outputs', default=None, help='evaluation outputs root (also sets EVALSCOPE_OUTPUT_DIR)')
    serve.add_argument('--debug', action='store_true')

    prep = sub.add_parser(
        'prepare-offline',
        help='download built-in benchmark datasets into a cache pack for an air-gapped server',
        description='Download the ModelScope datasets of built-in benchmarks (and of built-in suites) and pack them '
        'as a dataset cache pack. Run it on a machine that reaches ModelScope, then import the pack in Eval Studio '
        '(Datasets > Built-in benchmarks & cache > Import) or POST it to /api/v1/datasets/cache.')
    prep.add_argument('benchmarks', nargs='*', metavar='BENCHMARK', help='built-in benchmark names, e.g. gsm8k sciq')
    prep.add_argument('--suite', action='append', default=[], metavar='SUITE',
                      help='a built-in suite (quick-checkup, chinese, math, knowledge, instruction, code; a unique '
                      'prefix such as "quick" works; "all" = every built-in suite); repeatable')
    prep.add_argument('-o', '--output', default='evalscope-datasets.tar.gz', help='pack to write (.tar.gz)')
    prep.add_argument('--include-bundled', action='store_true',
                      help='also pack datasets this image already ships (for a target running an older image)')
    prep.add_argument('--cache-dir', default=None,
                      help='download into (and keep) this directory instead of a temporary one')
    prep.add_argument('--strict', action='store_true', help='exit 1 when a benchmark is not supported offline')
    prep.add_argument('--json', action='store_true', help='print the report as JSON')

    bun = sub.add_parser('bundle-datasets', help="build the image's bundled datasets from a lock file (image build)")
    bun.add_argument('--lock', required=True, help='lock file (benchmarks and the sha256 of every file)')
    bun.add_argument('--out', required=True, help='bundle directory to fill')
    bun.add_argument('--source', default=None,
                     help='take the snapshots from this directory or prepare-offline pack instead of ModelScope')
    bun.add_argument('--write-lock', nargs='+', default=None, metavar='BENCHMARK',
                     help='(re)write the lock for these benchmarks from what is downloaded')
    return parser


def main(argv=None) -> int:
    args = build_parser().parse_args(argv)
    if args.command == 'serve':
        return _serve(args)
    if args.command == 'prepare-offline':
        return _prepare_offline(args)
    if args.command == 'bundle-datasets':
        return _bundle_datasets(args)
    return 2


if __name__ == '__main__':
    sys.exit(main())
