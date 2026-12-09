#!/usr/bin/env python3
"""Capture bounded, read-only host networking evidence before/after task work."""
import argparse
import json
import os
from pathlib import Path
import subprocess

COMMANDS = {
    'links': ['ip', '-j', 'link', 'show'],
    'addresses': ['ip', '-j', 'address', 'show'],
    'routes': ['ip', '-j', 'route', 'show', 'table', 'all'],
    'bridge_members': ['bridge', '-j', 'link', 'show'],
    'iptables': ['iptables-save'],
    'nftables': ['nft', '-j', 'list', 'ruleset'],
    'docker_services': ['systemctl', 'show', 'docker.service', 'containerd.service',
                        '--property=ActiveState,MainPID,ExecStart,FragmentPath,DropInPaths'],
}


def capture():
    result = {'boot_id': Path('/proc/sys/kernel/random/boot_id').read_text().strip(),
              'network_namespace': os.readlink('/proc/self/ns/net')}
    for key, argv in COMMANDS.items():
        # Temporary files prevent Python from accumulating unbounded output.
        import tempfile
        with tempfile.TemporaryFile() as out:
            try:
                process = subprocess.run(argv, stdout=out, stderr=out, timeout=10)
                out.seek(0)
                value = out.read(131073)
                result[key] = {'exit_code': process.returncode,
                               'truncated': len(value) > 131072,
                               'output': value[:131072].decode(errors='replace')}
            except (OSError, subprocess.TimeoutExpired) as error:
                result[key] = {'error': str(error)}
    # Record daemon namespace and endpoints without environment variables or
    # daemon.json credential material.
    daemons = []
    for entry in Path('/proc').iterdir():
        if not entry.name.isdigit():
            continue
        try:
            argv = (entry / 'cmdline').read_bytes().split(b'\0')
            if argv and Path(os.fsdecode(argv[0])).name == 'dockerd':
                daemons.append({'pid': int(entry.name),
                    'netns': os.readlink(entry / 'ns/net'),
                    'argv': [os.fsdecode(x) for x in argv if x]})
        except (PermissionError, ProcessLookupError, FileNotFoundError):
            continue
    result['dockerd'] = daemons
    return result


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('output', type=Path)
    args = p.parse_args()
    with args.output.open('x') as stream:
        json.dump(capture(), stream, indent=2)


if __name__ == '__main__':
    main()
