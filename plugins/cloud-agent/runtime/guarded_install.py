#!/usr/bin/env python3
"""Run an official Cube installer only inside a separately verified task VM.

The VM's identity file is provisioned by cloud-init before installation. The
physical host boot/network namespace evidence must be recorded before launch.
This entrypoint never establishes isolation by starting a daemon to inspect it.
"""
import argparse
import json
import os
from pathlib import Path
import subprocess


def read(path):
    return Path(path).read_text().strip()


def require_isolated_vm(identity, host_boot_id, host_netns):
    if read('/etc/cloud-agent-cube-vm') != identity:
        raise RuntimeError('task VM identity mismatch')
    if read('/proc/sys/kernel/random/boot_id') == host_boot_id:
        raise RuntimeError('refusing the physical host kernel')
    result = subprocess.run(['systemd-detect-virt', '--vm'], check=True,
                            stdout=subprocess.PIPE, text=True, timeout=5)
    if result.stdout.strip() not in ('kvm', 'qemu'):
        raise RuntimeError('verified QEMU/KVM guest required')
    # Namespace inode IDs can collide across kernels. The boot ID check above
    # is authoritative; record the pair together, never compare inode alone.
    netns = os.readlink('/proc/self/ns/net')
    group = next((line[3:] for line in read('/proc/self/cgroup').splitlines()
                  if line.startswith('0::')), None)
    if group is None:
        raise RuntimeError('cgroup v2 required')
    root = Path('/sys/fs/cgroup') / group.lstrip('/')
    if read(root / 'memory.max') == 'max' or read(root / 'memory.swap.max') != '0':
        raise RuntimeError('finite MemoryMax and MemorySwapMax=0 required')
    if os.geteuid() != 0:
        raise RuntimeError('guest root required')
    return {'vm_identity': identity, 'host_boot_id': host_boot_id,
            'guest_boot_id': read('/proc/sys/kernel/random/boot_id'),
            'host_netns': host_netns, 'guest_netns': netns,
            'isolation': 'independent KVM kernel and network namespace'}


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--identity', required=True)
    p.add_argument('--host-boot-id', required=True)
    p.add_argument('--host-netns', required=True)
    p.add_argument('--evidence', type=Path, required=True)
    p.add_argument('command', nargs=argparse.REMAINDER)
    args = p.parse_args()
    if not args.command or args.command[0] == '--':
        p.error('provide explicit installer executable and arguments')
    evidence = require_isolated_vm(args.identity, args.host_boot_id, args.host_netns)
    args.evidence.parent.mkdir(parents=True, exist_ok=True)
    with args.evidence.open('x') as stream:
        json.dump(evidence, stream, indent=2)
    # No shell interpolation. This command may install Docker inside the VM;
    # neither the host daemon nor host interfaces are reachable by this kernel.
    env = os.environ.copy()
    env.pop("DOCKER_CONTEXT", None)
    env["DOCKER_HOST"] = "unix:///var/run/docker.sock"
    subprocess.run(args.command, check=True, timeout=1200, env=env)


if __name__ == '__main__':
    main()
