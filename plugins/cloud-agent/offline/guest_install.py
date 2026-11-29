#!/usr/bin/env python3
"""Install preloaded Cube resources in the verified, newly created KVM guest."""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import time
from common import extract, owned_guest, run, save
from guarded_install import require_isolated_vm

ROOT = Path('/opt/cloud-agent-offline')
DOCKER = ['docker', '--host', 'unix:///var/run/docker.sock']


def mysql_ready():
    owned_guest(ROOT)
    values = json.loads((ROOT / 'private.json').read_text())
    config = ('[client]\nuser=cube\npassword=' + values['CUBE_SANDBOX_MYSQL_PASSWORD'] + '\n').encode()
    for _ in range(180):
        try:
            result = subprocess.run(DOCKER + ['exec', '-i', 'cube-sandbox-mysql', 'mysql',
                '--defaults-extra-file=/dev/stdin', '-N', '-e', 'SELECT 1'],
                input=config, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3)
            if result.returncode == 0:
                return
        except subprocess.TimeoutExpired:
            pass
        time.sleep(2)
    raise RuntimeError('Cube MySQL did not become ready')


def dependencies():
    for name in ('guest-prereqs-noble-amd64', 'guest-extra-prereqs', 'guest-s3-prereqs'):
        extract(ROOT / 'assets' / (name + '.tar.gz'), ROOT)
    packages = {}
    # The S3 dependency closure also contains fuse 2, which conflicts with
    # Cube's required fuse3. Keep the fuse3 dependency closure and s3fs itself.
    for directory in ('guest-apt', 'guest-extra-apt', 'guest-s3-apt'):
        for path in sorted((ROOT / directory).glob('*.deb')):
            if path.name.startswith('fuse_'):
                continue
            key = path.name.split('_', 1)[0]
            packages.setdefault(key, path)
    env = dict(os.environ, DEBIAN_FRONTEND='noninteractive')
    installed = subprocess.check_output(['dpkg-query', '-W', '-f=${Package}\t${Version}\t${db:Status-Abbrev}\n'],
                                        text=True, timeout=10)
    versions = {}
    for line in installed.splitlines():
        name, version, status = line.split('\t')
        if status.startswith('ii'):
            versions[name] = version
    missing = []
    for path in packages.values():
        metadata = subprocess.check_output(['dpkg-deb', '-f', str(path), 'Package', 'Version'], text=True, timeout=10)
        fields = dict(line.split(': ', 1) for line in metadata.splitlines())
        if versions.get(fields['Package']) != fields['Version']:
            missing.append(path)
    if missing:
        run(['dpkg', '--force-confold', '-i', *missing], timeout=900, env=env)
    run(['dpkg', '--configure', '-a'], timeout=120, env=env)
    for command in ('docker', 'mkfs.xfs', 's3fs', 'umoci'):
        run(['which', command], stdout=subprocess.DEVNULL)


def data_disk():
    # Only the new, guarded guest's blank second disk can be formatted.
    probe = subprocess.run(['blkid', '/dev/vdb'], stdout=subprocess.PIPE, text=True, timeout=10)
    if probe.returncode != 2:
        raise RuntimeError('refusing to format a disk with an existing signature')
    run(['mkfs.xfs', '-m', 'reflink=1', '/dev/vdb'], timeout=60)
    Path('/data/cubelet').mkdir(parents=True, exist_ok=True)
    run(['mount', '/dev/vdb', '/data/cubelet'])
    with Path('/etc/fstab').open('a') as output:
        output.write('\n/dev/vdb /data/cubelet xfs defaults 0 2\n')


def load_images():
    images = json.loads((ROOT / 'assets/cube-images.json').read_text())
    for name, info in images.items():
        print('Loading local Cube image:', name, flush=True)
        run(DOCKER + ['load', '-i', ROOT / 'assets' / info['file']], timeout=180)
        # Exported archives retain digest references. Add only the pinned
        # aliases used by the fixed installer; there is no registry pull.
        run(DOCKER + ['image', 'inspect', info['pinned']], stdout=subprocess.DEVNULL)
        for tag in {info['source'], info['source'].replace('-cn.tencentcloudcr.com', '-int.tencentcloudcr.com'),
                    info['source'].replace('-int.tencentcloudcr.com', '-cn.tencentcloudcr.com')}:
            run(DOCKER + ['tag', info['pinned'], tag])


def network():
    links = json.loads(subprocess.check_output(['ip', '-j', '-4', 'address'], text=True, timeout=5))
    matches = [link['ifname'] for link in links
               if any(address.get('local') == '10.0.2.15' for address in link.get('addr_info', []))]
    if len(matches) != 1:
        raise RuntimeError('expected one SLIRP guest interface with address 10.0.2.15')
    interface = matches[0]
    import re
    if not re.fullmatch(r'[a-zA-Z0-9_.-]{1,15}', interface):
        raise RuntimeError('unexpected guest interface name')
    # SLIRP restricted mode omits the DHCP router. Cubelet still requires a
    # default-gateway fact when preparing its own sandbox network. This route
    # stays inside the dedicated VM: QEMU's restrict=on still blocks Internet.
    unit = Path('/etc/systemd/system/cloud-agent-virtual-gateway.service')
    unit.write_text('[Unit]\nDescription=Local SLIRP gateway for Cube\nAfter=network-online.target\n'
        'Wants=network-online.target\nBefore=cube-sandbox-cubelet.service\n'
        '[Service]\nType=oneshot\nRemainAfterExit=yes\n'
        'ExecStart=/usr/sbin/ip route replace default via 10.0.2.2 dev ' + interface + '\n'
        'ExecStart=/usr/bin/resolvectl dns ' + interface + ' 10.0.2.3\n'
        'ExecStart=/usr/bin/resolvectl domain ' + interface + ' ~.\n'
        '[Install]\nWantedBy=multi-user.target\n')
    run(['systemctl', 'daemon-reload'])
    run(['systemctl', 'enable', '--now', unit.name])
    save(ROOT / 'network.json', {'interface': interface, 'gateway': '10.0.2.2'})


def install_cube():
    extract(ROOT / 'assets/cube-offline.tar.gz', ROOT)
    bundle = ROOT / 'cube-sandbox-one-click-v0.7.3-amd64'
    values = {'CUBE_SANDBOX_NODE_IP': '10.0.2.15', 'CUBE_PVM_ENABLE': '0',
              'ONE_CLICK_ENABLE_S3LVOL': '0', 'ONE_CLICK_ENABLE_TENCENT_DOCKER_MIRROR': '0',
              'ONE_CLICK_RUN_QUICKCHECK': '0', 'WEB_UI_ENABLE': '0',
              'CUBE_SANDBOX_MINIO_IMAGE': 'cube-sandbox-int.tencentcloudcr.com/cube-sandbox/minio:RELEASE.2025-09-07T16-13-09Z'}
    values['CUBE_SANDBOX_ETH_NAME'] = json.loads((ROOT / 'network.json').read_text())['interface']
    for key in ('CUBE_SANDBOX_MYSQL_ROOT_PASSWORD', 'CUBE_SANDBOX_MYSQL_PASSWORD',
                'CUBE_SANDBOX_REDIS_PASSWORD', 'CUBE_SANDBOX_MINIO_ROOT_PASSWORD',
                'CUBE_API_KEY', 'CUBE_OPS_ADMIN_PASSWORD'):
        values[key] = secrets.token_hex(24)
    save(ROOT / 'private.json', values)
    env_file = bundle / '.env'
    fd = os.open(env_file, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, 'w') as output:
        output.write(''.join(k + '=' + v + '\n' for k, v in values.items()))
    drop = Path('/etc/systemd/system/cube-sandbox-mysql.service.d')
    drop.mkdir(parents=True, exist_ok=True)
    (drop / '90-cold-init.conf').write_text('[Service]\nTimeoutStartSec=600\nRestart=no\nExecStartPost=\n'
        'ExecStartPost=/usr/bin/python3 /opt/cloud-agent-offline/guest_install.py mysql-ready\n')
    for unit, component in [('cubemaster', 'CubeMaster'), ('cube-templatecenter', 'CubeTemplateCenter')]:
        drop = Path('/etc/systemd/system/cube-sandbox-' + unit + '.service.d')
        drop.mkdir(parents=True, exist_ok=True)
        (drop / '90-offline-vm.conf').write_text('[Service]\nTimeoutStartSec=600\n'
            'ExecStartPre=/usr/bin/python3 /opt/cloud-agent-offline/guest_configure.py ' + component + '\n')
    env = dict(os.environ, **values, DOCKER_HOST='unix:///var/run/docker.sock')
    env.pop('DOCKER_CONTEXT', None)
    # Dependency completeness must not depend on Internet access even when the
    # eventual agent network policy permits outbound traffic.
    env.update(HTTP_PROXY='http://127.0.0.1:9', HTTPS_PROXY='http://127.0.0.1:9',
               http_proxy='http://127.0.0.1:9', https_proxy='http://127.0.0.1:9',
               NO_PROXY='localhost,127.0.0.1,10.0.2.15', no_proxy='localhost,127.0.0.1,10.0.2.15')
    run(['bash', bundle / 'install.sh', '--yes'], env=env, cwd=bundle, timeout=1500)
    # This is the standard hot-reloaded Cube quota policy. All other settings
    # remain as generated by the fixed upstream installer.
    import tomllib
    import yaml
    config_path = Path('/usr/local/services/cubetoolbox/Cubelet/config/config.toml')
    config = tomllib.loads(config_path.read_text())
    dynamic = Path(config['dynamic_config_path'])
    current = yaml.safe_load(dynamic.read_text()) or {}
    current.setdefault('host', {}).setdefault('quota', {})['paused_resource_release_ratio'] = 1.0
    temporary = dynamic.with_suffix('.offline.tmp')
    temporary.write_text(yaml.safe_dump(current, sort_keys=False))
    os.replace(temporary, dynamic)


def ready():
    """A target can be active while its Wanted services are still failing."""
    import urllib.request
    units = ['mysql', 'redis', 'minio', 'coredns', 'cube-egress-net', 'cube-egress',
             'cube-proxy', 'cube-lifecycle-manager', 'cubeops', 'cubelet',
             'cubemaster', 'cube-templatecenter', 'cube-api']
    values = json.loads((ROOT / 'private.json').read_text())
    request = urllib.request.Request('http://127.0.0.1:3000/templates',
        headers={'Authorization': 'Bearer ' + values['CUBE_API_KEY']})
    deadline = time.monotonic() + 300
    stable_since = None
    waiting = units
    while time.monotonic() < deadline:
        waiting = [name for name in units if subprocess.run(
            ['systemctl', 'is-active', '--quiet', 'cube-sandbox-' + name + '.service'],
            timeout=5).returncode != 0]
        api_ready = False
        if not waiting:
            try:
                with urllib.request.urlopen(request, timeout=10) as response:
                    api_ready = response.status == 200
            except OSError:
                pass
        if not waiting and api_ready:
            stable_since = stable_since or time.monotonic()
            if time.monotonic() - stable_since >= 20:
                return
        else:
            stable_since = None
        time.sleep(2)
    raise RuntimeError('Cube did not remain ready; inspect service journals: ' + ', '.join(waiting))


def secure_cubeops():
    """Replace upstream's seeded password via its public API before attaching users."""
    import urllib.error
    import urllib.request
    owned_guest(ROOT)
    password = json.loads((ROOT / 'private.json').read_text())['CUBE_OPS_ADMIN_PASSWORD']
    # This deployment is new and owned. The upstream seed is admin/admin;
    # CUBE_OPS_ADMIN_PASSWORD itself is not an upstream configuration option.
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

    def request(path, body, token=None):
        headers = {'Content-Type': 'application/json'}
        if token:
            headers['Authorization'] = 'Bearer ' + token
        req = urllib.request.Request('http://127.0.0.1:3010/api/v1/auth/' + path,
            data=json.dumps(body).encode(), headers=headers, method='POST')
        try:
            with opener.open(req, timeout=15) as response:
                data = response.read(16385)
                if len(data) > 16384:
                    raise RuntimeError('CubeOps auth response exceeds limit')
                return response.status, json.loads(data) if data else {}
        except urllib.error.HTTPError as error:
            # Neither response bodies nor access tokens belong in install logs.
            status = error.code
            error.close()
            return status, {}

    def login(value):
        return request('login', {'username': 'admin', 'password': value})

    status, session = login(password)
    if status == 401:
        status, session = login('admin')
        if status != 200 or not session.get('accessToken'):
            raise RuntimeError('CubeOps initial admin login failed; inspect the owned guest')
        status, _ = request('change-password', {'oldPassword': 'admin', 'newPassword': password},
                            session['accessToken'])
        if status != 204:
            raise RuntimeError('CubeOps admin password change failed')
        status, session = login(password)
    if status != 200 or not session.get('accessToken'):
        raise RuntimeError('CubeOps generated admin password verification failed')
    status, _ = login('admin')
    if status != 401:
        raise RuntimeError('CubeOps default admin password was not rejected')
    save(ROOT / 'cubeops-auth-verification.json',
         {'generated_password_accepted': True, 'default_password_rejected': True})


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('action', choices=['install', 'mysql-ready', 'ready'])
    p.add_argument('--identity')
    p.add_argument('--host-boot-id')
    p.add_argument('--host-netns')
    args = p.parse_args()
    if args.action == 'mysql-ready':
        mysql_ready()
        return
    if args.action == 'ready':
        owned_guest(ROOT)
        ready()
        return
    proof = require_isolated_vm(args.identity, args.host_boot_id, args.host_netns)
    save(ROOT / 'isolation.json', proof)
    if (ROOT / 'install-state.json').exists():
        raise RuntimeError('installation already attempted; inspect its phase instead of replaying it')
    for phase, function in [('dependencies', dependencies), ('network', network), ('data-disk', data_disk),
                            ('images', load_images), ('cube', install_cube), ('ready', ready),
                            ('cubeops-auth', secure_cubeops)]:
        save(ROOT / 'install-state.json', {'phase': phase, 'complete': False})
        function()
    save(ROOT / 'install-state.json', {'phase': 'complete', 'complete': True})
    print('CUBE_OFFLINE_INSTALLED', flush=True)


if __name__ == '__main__':
    main()
