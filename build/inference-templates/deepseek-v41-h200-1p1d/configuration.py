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


def make_commands(args):
    commands, devices = common_configuration.make_commands(args)
    ordinals = cuda_ordinals(devices)
    overlay = tempfile.TemporaryDirectory(prefix='h200-', dir=args.cache_dir)
    atexit.register(overlay.cleanup)
    build_overlay(Path(overlay.name))
    for role in ('prefill', 'decode'):
        env = commands[role]['env']
        env['CUDA_DEVICE_ORDER'] = 'PCI_BUS_ID'
        env['CUDA_VISIBLE_DEVICES'] = ordinals[role]
        # @@ Workers import the shape-checked Humming copy before the installed package.
        env['PYTHONPATH'] = os.pathsep.join(filter(None, (overlay.name, env['PYTHONPATH'])))
    return commands, devices
