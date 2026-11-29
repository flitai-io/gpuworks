#!/usr/bin/env python3
"""Prepare an independent Cube VM and install the local Hermes template.

Only bundled files are used. No host Docker or network configuration is changed.
With --controller, this also installs the signed plugin and attaches the runtime.
"""
import argparse
import json
import os
from pathlib import Path
import platform
import pwd
import re
import shutil
import socket
import subprocess
import sys
import time
from attach import APPROVAL, admin_session, attach
from common import PLUGIN_PACKAGE, extract, run, save, verify, verify_plugin


class Installer:
    def __init__(self, args):
        self.args = args
        self.bundle = Path(__file__).resolve().parent
        self.root = args.state.resolve()
        self.manifest = verify(self.bundle)
        verify_plugin(args.gpuworks, args.gpuworks_config, self.bundle / PLUGIN_PACKAGE, self.manifest, site=True, db=args.gpuworks_db)
        self.unit = args.name + '.service'
        self.ssh = ['ssh', '-i', str(self.root / 'vm-key'), '-p', str(args.ssh_port),
                    '-o', 'BatchMode=yes', '-o', 'ConnectTimeout=5',
                    '-o', 'StrictHostKeyChecking=yes', '-o', 'UserKnownHostsFile=' + str(self.root / 'known_hosts'),
                    'ubuntu@127.0.0.1']

    def privileged(self, argv, **kwargs):
        if self.args.sudo_password_file:
            password = self.args.sudo_password_file.read_bytes().strip() + b'\n'
            return run(['sudo', '-S', '-p', '', '--', *argv], input=password, **kwargs)
        return run(['sudo', '-n', '--', *argv], **kwargs)

    def phase(self, phase):
        save(self.root / 'install-state.json', {'phase': phase, 'unit': self.unit})
        print(phase, flush=True)

    def launch(self):
        a = self.args
        if self.root.exists():
            raise RuntimeError('state directory exists; inspect status and logs instead of replaying installation')
        if not re.fullmatch(r'cloud-agent-[a-z0-9-]{1,40}', a.name):
            raise RuntimeError('name must start cloud-agent- and contain simple lowercase letters/digits')
        if not all(re.fullmatch(r'[A-Za-z0-9/_.-]+', str(p)) for p in (self.root, self.bundle)):
            raise RuntimeError('installation paths must contain only letters, digits, / _ . -')
        if shutil.disk_usage(self.root.parent).free < 35 * 1024**3:
            raise RuntimeError('at least 35 GiB free space required')
        for port in (a.ssh_port, a.api_port, a.proxy_port, a.https_port):
            with socket.socket() as probe:
                probe.bind(('127.0.0.1', port))
        unit_path = Path('/etc/systemd/system') / self.unit
        if unit_path.exists():
            raise RuntimeError('system service already exists; no replacement is performed')
        self.root.mkdir(mode=0o700)
        self.phase('preparing-vm')
        self.privileged(['python3', self.bundle / 'network_baseline.py', self.root / 'network-before.json'])
        self.privileged(['python3', self.bundle / 'compare_network.py',
                         self.root / 'network-before.json', self.root / 'network-before.json'],
                        stdout=subprocess.DEVNULL)
        extract(self.bundle / 'assets/qemu-runtime.tar.gz', self.root)
        # The portable runtime archive stores its entries relative to runtime/.
        runtime = self.root / 'runtime'
        if not (runtime / 'usr/bin/qemu-system-x86_64').is_file():
            raise RuntimeError('portable QEMU archive has an unexpected root')
        run(['ssh-keygen', '-q', '-t', 'ed25519', '-N', '', '-f', self.root / 'vm-key'])
        args = ['--directory', str(self.root / 'vm'), '--runtime', str(runtime),
                '--base', str(self.bundle / 'assets/ubuntu-noble-amd64.qcow2'),
                '--ssh-public-key', str(self.root / 'vm-key.pub'), '--name', a.name,
                '--ssh-port', str(a.ssh_port), '--api-port', str(a.api_port), '--guest-api-port', '3000',
                '--proxy-http-port', str(a.proxy_port), '--proxy-https-port', str(a.https_port),
                '--memory-mib', '8192', '--cpus', '4', '--cube-data', '--broker-port', str(a.broker_port)]
        if a.offline_network:
            args.append('--restricted-network')
        launcher = self.bundle / 'portable_vm.py'
        run(['python3', launcher, 'prepare', *args])
        account = pwd.getpwuid(os.getuid())
        content = ('[Unit]\nDescription=GPUWorks isolated offline Cube runtime\nAfter=network.target\n'
                   '[Service]\nType=simple\nUser=' + account.pw_name + '\nSupplementaryGroups=kvm\n'
                   'ExecStart=/usr/bin/python3 ' + str(launcher) + ' launch ' + ' '.join(args) + '\n'
                   'MemoryMax=12G\nMemorySwapMax=0\nCPUQuota=400%\nTimeoutStopSec=90\n'
                   'KillMode=control-group\nRestart=no\n[Install]\nWantedBy=multi-user.target\n')
        local_unit = self.root / self.unit
        local_unit.write_text(content)
        self.privileged(['install', '-m', '0644', local_unit, unit_path])
        self.privileged(['systemctl', 'daemon-reload'])
        self.privileged(['systemctl', 'start', self.unit])
        identity = json.loads((self.root / 'vm/manifest.json').read_text())['identity']
        self.identity = identity
        self.wait_ssh()

    def wait_ssh(self):
        deadline = time.monotonic() + 300
        first = [v.replace('StrictHostKeyChecking=yes', 'StrictHostKeyChecking=accept-new') for v in self.ssh]
        while time.monotonic() < deadline:
            try:
                result = subprocess.run(first + ['cat', '/etc/cloud-agent-cube-vm'],
                                        stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=15, text=True)
            except subprocess.TimeoutExpired:
                # cloud-init and the first SSH login compete with cold disk
                # initialization. A single probe deadline is not a VM failure.
                time.sleep(2)
                continue
            if result.returncode == 0:
                if result.stdout.strip() != self.identity:
                    raise RuntimeError('new guest identity mismatch')
                return
            time.sleep(2)
        raise RuntimeError('VM SSH startup timed out; VM and logs retained')

    def guest(self, code, *, timeout=60, output=None):
        guard = 'from pathlib import Path\nassert Path("/etc/cloud-agent-cube-vm").read_text().strip()==' + repr(self.identity) + '\n'
        return run(self.ssh + ['sudo', 'python3', '-'], input=(guard + code).encode(),
                   stdout=output, timeout=timeout)

    def stage(self):
        self.phase('staging-local-assets')
        self.guest('import os\np=Path("/opt/cloud-agent-offline");p.mkdir(mode=0o700,exist_ok=True)\n'
                   'assert not (p/"install-state.json").exists(), "guest installation already attempted"\n'
                   'os.chown(p,1000,1000)\n(p/"assets").mkdir(exist_ok=True)\nos.chown(p/"assets",1000,1000)\n')
        files = ['guest_install.py', 'guest_configure.py', 'common.py', 'guarded_install.py', 'oci_registry.py',
                 'template-builder', 'guest_template.py', 'bundle.json']
        files += [name for name in self.manifest['files'] if name.startswith('assets/') and
                  name not in ('assets/qemu-runtime.tar.gz', 'assets/ubuntu-noble-amd64.qcow2')]
        for name in files:
            target = '/opt/cloud-agent-offline/' + ('assets/' if name.startswith('assets/') else '')
            argv = ['scp', '-q', '-i', str(self.root / 'vm-key'), '-P', str(self.args.ssh_port),
                    '-o', 'StrictHostKeyChecking=yes', '-o', 'UserKnownHostsFile=' + str(self.root / 'known_hosts'),
                    str(self.bundle / name), 'ubuntu@127.0.0.1:' + target]
            run(argv, timeout=240)
        self.guest('import os\nos.chmod("/opt/cloud-agent-offline/template-builder",0o755)\n')

    def install(self):
        self.phase('installing-offline-cube')
        host_boot = Path('/proc/sys/kernel/random/boot_id').read_text().strip()
        host_netns = os.readlink('/proc/self/ns/net')
        argv = self.ssh + ['sudo', 'systemd-run', '--wait', '--pipe', '--unit=cloud-agent-offline-install',
               '-p', 'MemoryMax=3G', '-p', 'MemorySwapMax=0', '-p', 'CPUQuota=200%',
               '-p', 'RuntimeMaxSec=2400', '-p', 'TimeoutStopSec=15',
               'python3', '/opt/cloud-agent-offline/guest_install.py', 'install',
               '--identity', self.identity, '--host-boot-id', host_boot, '--host-netns', host_netns]
        with (self.root / 'guest-install.log').open('xb') as log:
            run(argv, timeout=2430, stdout=log, stderr=subprocess.STDOUT)
        self.phase('preparing-offline-hermes-template')
        with (self.root / 'template.log').open('xb') as log:
            run(self.ssh + ['sudo', 'systemd-run', '--wait', '--pipe', '--unit=cloud-agent-offline-template',
                '-p', 'MemoryMax=512M', '-p', 'MemorySwapMax=0', '-p', 'CPUQuota=100%',
                '-p', 'RuntimeMaxSec=900', '-p', 'TimeoutStopSec=5',
                'python3', '/opt/cloud-agent-offline/guest_template.py', '--identity', self.identity],
                timeout=930, stdout=log, stderr=subprocess.STDOUT)
        self.phase('writing-private-runtime-config')
        with (self.root / 'guest-result.json').open('xb') as output:
            self.guest('print(Path("/opt/cloud-agent-offline/runtime-result.json").read_text())\n', output=output)
        result = json.loads((self.root / 'guest-result.json').read_text())
        cfg = {'default_agent': 'hermes', 'hermes_template_id': result['template_id'],
               'hermes_compatibility_sha256': self.manifest['hermes_compatibility_sha256'],
               'broker_base_url': 'http://10.0.2.100:' + str(self.args.broker_port),
               'origin': '', 'secure_cookie': False, 'buffer_tool_responses': True, 'idle_seconds': 900,
               'node_id': self.args.name, 'node_name': 'CubeSandbox offline node',
               'capacity_cpu': 2, 'capacity_memory_mib': 2048,
               'cube': {'APIURL': 'http://127.0.0.1:' + str(self.args.api_port), 'APIKey': result['api_key'],
                        'SandboxDomain': 'cube.app', 'ProxyNodeIP': '127.0.0.1',
                        'ProxyPortHTTP': self.args.proxy_port, 'ProxyScheme': 'http'}}
        save(self.root / 'plugin-config.json', cfg)
        self.privileged(['python3', self.bundle / 'network_baseline.py', self.root / 'network-after.json'])
        with (self.root / 'network-comparison.json').open('xb') as output:
            self.privileged(['python3', self.bundle / 'compare_network.py',
                             self.root / 'network-before.json', self.root / 'network-after.json'], stdout=output)
        self.privileged(['systemctl', 'enable', self.unit])
        self.phase('runtime-ready')
        print('Private plugin configuration:', self.root / 'plugin-config.json')


def provision(worker):
    args = worker.args
    state_path = worker.root / 'install-state.json'
    if args.controller and state_path.is_file() and not args.resume_stage:
        if json.loads(state_path.read_text()) == {'phase': 'runtime-ready', 'unit': worker.unit}:
            return json.loads((worker.root / 'plugin-config.json').read_text())
    if args.resume_stage:
        state = json.loads((worker.root / 'install-state.json').read_text())
        saved = json.loads((worker.root / 'vm/manifest.json').read_text())
        expected = {'name': args.name, 'ssh_port': args.ssh_port, 'api_port': args.api_port,
                    'proxy_http_port': args.proxy_port, 'proxy_https_port': args.https_port,
                    'broker_port': args.broker_port, 'restricted_network': args.offline_network}
        if state != {'phase': 'staging-local-assets', 'unit': worker.unit} or any(saved['args'][k] != v for k, v in expected.items()):
            raise RuntimeError('resume requires the same VM and an interrupted asset-transfer phase')
        worker.identity = saved['identity']
    else:
        worker.launch()
    worker.stage()
    worker.install()
    if args.controller:
        return json.loads((worker.root / 'plugin-config.json').read_text())


def main():
    os.umask(0o077)
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--gpuworks', type=Path, required=True, help='GPUWorks binary with plugin verify-file')
    p.add_argument('--gpuworks-db', type=Path, help='existing SQLite database with imported site trust')
    p.add_argument('--gpuworks-config', type=Path, help='server.yaml with trusted publisher issuers')
    p.add_argument('--controller', help='install and attach to this GPUWorks HTTP(S) origin')
    p.add_argument('--username', default='admin', help='GPUWorks administrator for --controller')
    p.add_argument('--password-file', type=Path, help='private GPUWorks administrator password file')
    p.add_argument('--approve', help='package approval digest from the preview run')
    p.add_argument('--state', type=Path, required=True)
    p.add_argument('--name', default='cloud-agent-offline')
    p.add_argument('--ssh-port', type=int, default=29022)
    p.add_argument('--api-port', type=int, default=29030)
    p.add_argument('--proxy-port', type=int, default=29080)
    p.add_argument('--https-port', type=int, default=29443)
    p.add_argument('--broker-port', type=int, default=28842)
    p.add_argument('--offline-network', action='store_true', help='block guest Internet; keep only local model broker forwarding')
    p.add_argument('--resume-stage', action='store_true', help='resume an interrupted asset transfer before any guest installation attempt')
    p.add_argument('--sudo-password-file', type=Path, help='optional existing private credential file, never copied into the guest/bundle')
    args = p.parse_args()
    if (args.approve is not None or args.password_file is not None) and not args.controller:
        p.error('--approve and --password-file require --controller')
    if args.approve is not None and not APPROVAL.fullmatch(args.approve):
        p.error('invalid package approval digest')
    if os.geteuid() == 0:
        p.error('run as the dedicated runtime user; sudo is used only for the owned VM service and read-only baseline')
    if platform.machine() not in ('x86_64', 'amd64') or not Path('/dev/kvm').exists():
        p.error('Linux x86_64 with usable KVM is required')
    from portable_vm import bounded_cgroup
    bounded_cgroup()
    for port in (args.ssh_port, args.api_port, args.proxy_port, args.https_port, args.broker_port):
        if not 1024 <= port <= 65535:
            p.error('ports must be 1024..65535')
    worker = Installer(args)
    try:
        if args.controller:
            with admin_session(args.controller, args.username, args.password_file) as controller:
                installed = attach(controller, worker.manifest, worker.bundle / PLUGIN_PACKAGE, None, args.approve,
                                   provision=lambda: provision(worker))
                if installed:
                    overview = controller.request('/x/' + worker.manifest['plugin_id'] + '/overview')
                    if not any(model['ready'] for model in overview['models'] or []):
                        raise RuntimeError('runtime attached; start a compatible model deployment authorized for this plugin and rerun')
                    print('Agent ready: provision a customer account in the plugin management page.')
        else:
            provision(worker)
    except (RuntimeError, OSError, subprocess.SubprocessError) as error:
        p.exit(1, str(error) + '\n')


if __name__ == '__main__':
    main()
