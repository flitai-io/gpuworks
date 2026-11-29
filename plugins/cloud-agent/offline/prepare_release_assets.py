#!/usr/bin/env python3
"""Resolve the checked-in Linux amd64 recipe into build_bundle.py inputs."""
import argparse
import json
from pathlib import Path

from common import PLUGIN_PACKAGE, digest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--prepared', type=Path, required=True,
                        help='root of the prepared or extracted distribution assets')
    parser.add_argument('--plugin', type=Path, required=True, help='newly signed .gwpkg')
    parser.add_argument('--plugin-id', required=True)
    parser.add_argument('--plugin-version', required=True)
    parser.add_argument('--template-builder', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True, help='new asset map JSON for build_bundle.py')
    args = parser.parse_args()

    here = Path(__file__).resolve().parent
    recipe = json.loads((here / 'release-inputs-linux-amd64.json').read_text())
    files = {}
    for name, relative in recipe['source_files'].items():
        source = here.parent / relative
        files[name] = {'path': str(source), 'sha256': digest(source)}
    for name, expected in recipe['prepared_files'].items():
        source = args.prepared.resolve() / name
        if not source.is_file() or source.is_symlink():
            parser.error('required prepared file is missing or is a symlink: ' + name)
        files[name] = {'path': str(source), 'sha256': expected}
    for name, source in ((PLUGIN_PACKAGE, args.plugin), ('template-builder', args.template_builder)):
        if not source.is_file() or source.is_symlink():
            parser.error('required build output is missing or is a symlink: ' + str(source))
        files[name] = {'path': str(source.absolute()), 'sha256': digest(source)}
    with args.output.open('x', encoding='utf-8') as output:
        json.dump({'plugin_id': args.plugin_id, 'plugin_version': args.plugin_version,
                   'hermes_manifest': recipe['hermes_manifest'],
                   'hermes_compatibility_sha256': recipe['hermes_compatibility_sha256'],
                   'files': files}, output, indent=2, sort_keys=True)
        output.write('\n')


if __name__ == '__main__':
    main()
