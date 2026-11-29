#!/usr/bin/env python3
"""Compare physical-host topology, firewall order and Docker ownership snapshots."""
import argparse
import json
from pathlib import Path


def stable(value):
    if isinstance(value, list):
        return [stable(item) for item in value]
    if isinstance(value, dict):
        # Only lifetimes and traffic counters can legitimately advance. Chain
        # order, handles, routes, addresses, endpoints and process IDs remain.
        return {key: stable(item) for key, item in value.items()
                if key not in ('expires', 'valid_life_time', 'preferred_life_time', 'packets', 'bytes')}
    return value


def compare(before, after):
    changed = []
    for name in ('boot_id', 'network_namespace', 'dockerd', 'docker_services',
                 'links', 'addresses', 'routes', 'bridge_members', 'iptables', 'nftables'):
        a, b = before[name], after[name]
        if name not in ('boot_id', 'network_namespace', 'dockerd'):
            if any(not isinstance(v, dict) or v.get('exit_code') != 0 or
                   v.get('truncated') or v.get('error') or 'output' not in v for v in (a, b)):
                raise RuntimeError('missing complete network evidence: ' + name)
            a, b = a['output'], b['output']
            if name == 'iptables':
                a = '\n'.join(line for line in a.splitlines() if not line.startswith('#'))
                b = '\n'.join(line for line in b.splitlines() if not line.startswith('#'))
            if name in ('links', 'addresses', 'routes', 'bridge_members', 'nftables'):
                a, b = stable(json.loads(a)), stable(json.loads(b))
        if a != b:
            changed.append(name)
    return changed


if __name__ == '__main__':
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('before', type=Path)
    p.add_argument('after', type=Path)
    args = p.parse_args()
    changed = compare(json.loads(args.before.read_text()), json.loads(args.after.read_text()))
    print(json.dumps({'unchanged': not changed, 'changed_sections': changed}))
    raise SystemExit(bool(changed))
