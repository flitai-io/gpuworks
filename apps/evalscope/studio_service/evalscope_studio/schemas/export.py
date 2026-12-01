"""Export every contract model as one JSON Schema document (for the front end's generated types).

    python -m evalscope_studio.schemas.export > ../studio/src/api/generated/contracts.schema.json
    python -m evalscope_studio.schemas.export --check FILE   # exit 1 when FILE is stale

All :class:`~.base.StudioModel` subclasses defined in modules of this package are exported under
``$defs`` by class name (generic ``Page[T]`` is not exported; the front end defines ``Page<T>``), and
so are the request models the library modules keep next to their code (Pydantic models defined in
``evalscope_studio.{benchmarks,scoring,results,plugins,preview}``, when installed). Two models with the same
class name are an error.
"""

import argparse
import importlib
import inspect
import json
import pkgutil
import sys
from typing import Dict, List, Type

from pydantic import BaseModel
from pydantic.json_schema import models_json_schema

from .. import schemas
from .base import Page, StudioModel, StudioRequest

SCHEMA_ID = 'evalscope-studio-contracts'


LIBRARY_PACKAGES = ('benchmarks', 'scoring', 'results', 'plugins', 'preview')


def _modules():
    for info in sorted(pkgutil.iter_modules(schemas.__path__), key=lambda m: m.name):
        if info.name != 'export':
            yield importlib.import_module(f'{schemas.__name__}.{info.name}'), StudioModel
    for package_name in LIBRARY_PACKAGES:
        try:
            package = importlib.import_module(f'evalscope_studio.{package_name}')
        except ImportError:
            continue
        for info in sorted(pkgutil.iter_modules(package.__path__), key=lambda m: m.name):
            yield importlib.import_module(f'{package.__name__}.{info.name}'), BaseModel


def contract_models() -> List[Type[BaseModel]]:
    found: Dict[str, Type[BaseModel]] = {}
    for module, base in _modules():
        for name, obj in inspect.getmembers(module, inspect.isclass):
            if (not issubclass(obj, base) or obj.__module__ != module.__name__ or name.startswith('_')
                    or obj in (StudioModel, StudioRequest, BaseModel)):
                continue
            if obj is Page or getattr(obj, '__pydantic_generic_metadata__', {}).get('origin') is not None:
                continue
            if name in found and found[name] is not obj:
                raise SystemExit(f'duplicate contract model name {name}: {found[name].__module__} and {obj.__module__}')
            found[name] = obj
    return [found[k] for k in sorted(found)]


def build_document() -> dict:
    models = contract_models()
    _, top = models_json_schema([(m, 'serialization') for m in models], ref_template='#/$defs/{model}')
    return {'$schema': 'https://json-schema.org/draft/2020-12/schema', '$id': SCHEMA_ID,
            'title': 'Eval Studio API contracts', '$defs': top.get('$defs', {})}


def render() -> str:
    return json.dumps(build_document(), ensure_ascii=False, indent=2, sort_keys=True) + '\n'


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument('--check', metavar='FILE', help='compare with FILE instead of printing')
    args = parser.parse_args(argv)
    text = render()
    if args.check:
        with open(args.check, encoding='utf-8') as f:
            if f.read() != text:
                print(f'{args.check} is stale: run python -m evalscope_studio.schemas.export > {args.check}',
                      file=sys.stderr)
                return 1
        return 0
    sys.stdout.write(text)
    return 0


if __name__ == '__main__':
    sys.exit(main())
