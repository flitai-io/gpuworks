#!/usr/bin/env python3
"""Build the bundled Hermes template using public CubeAPI and a local registry."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import time
from common import extract, owned_guest, run, save

ROOT = Path('/opt/cloud-agent-offline')


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--identity', required=True)
    p.add_argument('--resume', action='store_true', help='poll a known build ID; never submit another build')
    args = p.parse_args()
    owned_guest(ROOT)
    if Path('/etc/cloud-agent-cube-vm').read_text().strip() != args.identity:
        p.error('guest identity mismatch')
    manifest = json.loads((ROOT / 'bundle.json').read_text())
    values = json.loads((ROOT / 'private.json').read_text())
    if args.resume:
        receipt = json.loads((ROOT / 'template.json').read_text())
        if not receipt.get('template_id') or not receipt.get('job_id') or receipt.get('image') != '127.0.0.1:5001/cloud-hermes@' + manifest['hermes_manifest']:
            raise RuntimeError('resuming requires a known pinned build receipt')
    elif (ROOT / 'template.json').exists():
        raise RuntimeError('template receipt exists; reconcile it before another submission')
    if not args.resume:
        extract(ROOT / 'assets/hermes-oci.tar.gz', ROOT)
    config = ROOT / 'cube-sdk.json'
    save(config, {'cube': {'APIURL': 'http://127.0.0.1:3000', 'APIKey': values['CUBE_API_KEY']}})
    registry = ['python3', str(ROOT / 'oci_registry.py'), '--layout', str(ROOT / 'hermes-oci'),
                '--manifest-digest', manifest['hermes_manifest'], '--repository', 'cloud-hermes', '--port', '5001']
    # Cube's build is asynchronous. Keep the local image source alive when a
    # request's outcome is unknown, so this wrapper's exit cannot break a build
    # already accepted by Cube. Only a confirmed terminal state releases it.
    unit = 'cloud-agent-offline-registry.service'
    state = subprocess.check_output(['systemctl', 'show', unit, '-p', 'LoadState', '--value'],
                                    text=True, timeout=5).strip()
    if args.resume:
        if subprocess.run(['systemctl', 'is-active', '--quiet', unit], timeout=5).returncode:
            raise RuntimeError('previous local registry is unavailable; inspect the known build')
    else:
        if state != 'not-found':
            raise RuntimeError('owned registry unit exists; inspect the previous build')
        run(['systemd-run', '--unit=' + unit, '-p', 'MemoryMax=96M', '-p', 'MemorySwapMax=0',
             '-p', 'CPUQuota=50%', '-p', 'TimeoutStopSec=5', *registry])
    terminal = False
    try:
        import urllib.request
        for _ in range(100):
            if subprocess.run(['systemctl', 'is-active', '--quiet', unit], timeout=5).returncode:
                raise RuntimeError('local image registry exited')
            try:
                with urllib.request.urlopen('http://127.0.0.1:5001/v2/', timeout=2) as r:
                    if r.status == 200:
                        break
            except OSError:
                time.sleep(0.1)
        else:
            raise RuntimeError('local image registry unavailable')
        command = [ROOT / 'template-builder', '--config', config, '--state', ROOT / 'template.json']
        if not args.resume:
            run([*command, '--action', 'build', '--name', 'cloud-hermes-offline-' + args.identity[:8],
                 '--image', '127.0.0.1:5001/cloud-hermes@' + manifest['hermes_manifest']], timeout=70)
        deadline = time.monotonic() + 780
        while time.monotonic() < deadline:
            result = subprocess.run([str(v) for v in [*command, '--action', 'status']], timeout=70)
            if result.returncode:
                # Status reads are idempotent. A transient read failure does
                # not justify resubmitting or terminating the image source.
                time.sleep(2)
                continue
            state = json.loads((ROOT / 'template.json').read_text())
            phase = state['phase'].lower()
            if phase == 'ready':
                terminal = True
                save(ROOT / 'runtime-result.json', {'template_id': state['template_id'],
                                                   'api_key': values['CUBE_API_KEY']})
                print('HERMES_OFFLINE_TEMPLATE_READY', flush=True)
                return
            if phase in ('failed', 'error'):
                terminal = True
                raise RuntimeError('template build failed; receipt and upstream error retained')
            time.sleep(2)
        raise RuntimeError('template build timed out; receipt retained')
    finally:
        if terminal:
            run(['systemctl', 'stop', unit], timeout=10)


if __name__ == '__main__':
    os.umask(0o077)
    main()
