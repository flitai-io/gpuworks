"""H200-only adapter for the shared four-GPU prefill and decode launcher."""

import atexit
import csv
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

import common_configuration

SITE = Path('/opt/sglang/lib/python3.12/site-packages')
PREFILL = Path('/opt/gpuworks/deepseek-v41-pd/prefill')
MODEL = Path('sglang/srt/models/deepseek_v4.py')
MODEL_SHA256 = {
    'prefill': '71c0b75a1ab8dd46d8f87b1ff48a684939a0430939c5e81e0c269ced41313104',
    'decode': '6213db4b9e7614135345f727e60733d7d22c8d1c4f16ad76452e1d70c694b85b',
}
SM90_SHA256 = 'ebbcc1d834a46087299d1148373f8be307afcb6b6a60a09c9ca3ff6711558fc5'


def align_w13(source):
    """Keep Humming's heuristic unless the TP4 W13 tile crosses the last column."""
    if hashlib.sha256(source).hexdigest() != SM90_SHA256:
        raise ValueError('Unexpected Humming SM90 source. Use the pinned runner image.')
    anchor = b'        config = {\n            "block_shape": (block_shape_m, block_shape_n, block_shape_k),'
    if source.count(anchor) != 1:
        raise ValueError('Missing SM90 heuristic for W13')
    guard = (b'        if (layer_config.shape_n, layer_config.shape_k) == (1152, 5120) and block_shape_n == 256:\n'
             b'            block_shape_n = 128\n\n')
    return source.replace(anchor, guard + anchor)


def build_overlay(directory):
    """Use an ephemeral copy of the installed package. Never edit the image or model."""
    source = SITE / 'humming'
    relative = Path('tune/sm90.py')
    fixed = align_w13((source / relative).read_bytes())
    target = directory / 'humming'
    shutil.copytree(source, target, ignore=shutil.ignore_patterns('__pycache__', '*.pyc'))
    (target / relative).write_bytes(fixed)


def cuda_ordinals(devices):
    """SGLang custom all-reduce requires numeric ordinals in CUDA PCI bus order."""
    output = subprocess.check_output(
        ['nvidia-smi', '--query-gpu=uuid,pci.bus_id', '--format=csv,noheader,nounits'], text=True)
    rows = [(uuid.strip(), pci.strip().lower()) for uuid, pci in csv.reader(output.splitlines())]
    assigned = devices['prefill'] + devices['decode']
    if (len(rows) != 8 or len(set(assigned)) != 8 or {u for u, _ in rows} != set(assigned)
            or len({bus for _, bus in rows}) != 8):
        raise ValueError('Exactly the eight assigned GPUs must be visible to the H200 launcher')
    positions = {u: str(i) for i, (u, _) in enumerate(sorted(rows, key=lambda row: row[1]))}
    return {role: ','.join(positions[u] for u in uuids) for role, uuids in devices.items()}


def synchronous_loader(site, role):
    # Each rank otherwise runs a second 32-thread executor for CPU weights.
    # Under PRoot its GIL hand-offs saturate the tracer. Use SGLang's inline
    # submission path for the tensor copies, keeping shard reads parallel.
    raw = (site / MODEL).read_bytes()
    flag = b'use_async_loading = should_async_load(loaded_weight)'
    if hashlib.sha256(raw).hexdigest() != MODEL_SHA256[role] or raw.count(flag) != 1:
        raise ValueError(f'Unexpected {role} weight loader. Use the pinned runner image.')
    return raw.replace(flag, b'use_async_loading = False')


def sglang_tree(site, directory, overrides):
    """Copy only selected files, linking untouched subpackages from the pinned image."""
    parents = {p for name in overrides for p in name.parents if p.parts}
    for rel in sorted(parents):
        (directory / rel).mkdir(parents=True, exist_ok=True)
        for child in (site / rel).iterdir():
            name = child.relative_to(site)
            if child.name == '__pycache__' or name in parents or name in overrides:
                continue
            # @@ Workers import unmodified sibling modules from the image.
            (directory / name).symlink_to(child, target_is_directory=child.is_dir())
    for name, data in overrides.items():
        (directory / name).write_bytes(data)


def make_commands(args):
    commands, devices = common_configuration.make_commands(args)
    ordinals = cuda_ordinals(devices)
    overlay = tempfile.TemporaryDirectory(prefix='h200-', dir=args.cache_dir)
    atexit.register(overlay.cleanup)
    build_overlay(Path(overlay.name))
    sites = {'prefill': PREFILL, 'decode': SITE}
    overrides = {role: {} for role in sites}
    for role, site in sites.items():
        env = commands[role]['env']
        if env.get('container_execmode') == 'P1':
            # PRoot traces both roles on one thread. Callable engines do not
            # inherit runveilEnv's BLAS limits. Bound the tokenizer pool too.
            for pool in ('OMP', 'MKL', 'OPENBLAS', 'NUMEXPR', 'TORCH', 'RAYON'):
                env.setdefault(pool + '_NUM_THREADS', '4')
            overrides[role][MODEL] = synchronous_loader(site, role)
        env['CUDA_DEVICE_ORDER'] = 'PCI_BUS_ID'
        env['CUDA_VISIBLE_DEVICES'] = ordinals[role]
        # @@ Workers import the shape-checked Humming copy before the installed package.
        env['PYTHONPATH'] = os.pathsep.join(filter(None, (overlay.name, env['PYTHONPATH'])))
    for role, files in overrides.items():
        if files:
            target = Path(overlay.name) / role
            sglang_tree(sites[role], target, files)
            env = commands[role]['env']
            env['PYTHONPATH'] = os.pathsep.join((str(target), env['PYTHONPATH']))
    return commands, devices
