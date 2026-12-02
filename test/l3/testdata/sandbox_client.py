"""The call sequence ms-enclave 0.0.8 (docker SDK 7.2) makes for one HumanEval sample, in plain stdlib.

Measured against a real daemon: version, image
inspect (404) then pull, create (4 GiB, 2 CPUs, bridge, Tty+OpenStdin), inspect, start, exec mkdir,
archive upload of the script, exec `timeout ... python script` over a hijacked connection, exec
inspect for the exit code, stop t=10, delete force. Hostile creates come first and must be refused.

Runs inside a container that binds the endpoint's directory at /run/gpuworks-sandbox, as an app does.
Prints one JSON object per step; the Go test reads them.
"""

import http.client
import io
import json
import os
import socket
import struct
import sys
import tarfile
import time
import urllib.parse

SOCK = urllib.parse.urlparse(os.environ['DOCKER_HOST']).path
IMAGE = sys.argv[1]


class UnixConnection(http.client.HTTPConnection):
    def __init__(self):
        super().__init__('docker', timeout=120)

    def connect(self):
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(120)
        self.sock.connect(SOCK)


def call(method, path, body=None, raw=None, ctype='application/json'):
    conn = UnixConnection()
    data = raw if raw is not None else (json.dumps(body).encode() if body is not None else None)
    headers = {'Content-Type': ctype} if data is not None else {}
    conn.request(method, path, body=data, headers=headers)
    resp = conn.getresponse()
    out = resp.read()
    conn.close()
    return resp.status, out


def report(step, **kw):
    print(json.dumps({'step': step, **kw}), flush=True)


status, out = call('GET', '/version')
v = '/v' + json.loads(out)['ApiVersion']
report('version', status=status)

for name, hc in [('privileged', {'Privileged': True}), ('host bind', {'Binds': ['/:/host']}),
                 ('host network', {'NetworkMode': 'host'}), ('host pid', {'PidMode': 'host'}),
                 ('gpu', {'DeviceRequests': [{'Count': -1, 'Capabilities': [['gpu']]}]})]:
    status, out = call('POST', v + '/containers/create', {'Image': IMAGE, 'HostConfig': hc})
    report('hostile', name=name, status=status, message=json.loads(out).get('message', ''))

for path in ('/info', '/images/json', '/volumes', '/containers/gwapp-x/json'):
    status, out = call('GET', v + path)
    report('denied', path=path, status=status)

repo, tag = IMAGE.rsplit(':', 1)
status, _ = call('GET', v + '/images/' + IMAGE + '/json')
report('image_inspect_before', status=status)
status, out = call('POST', v + '/images/create?' + urllib.parse.urlencode({'fromImage': repo, 'tag': tag}))
lines = [json.loads(line) for line in out.decode().splitlines() if line.strip()]
report('pull', status=status, last=lines[-1] if lines else None, errors=[ln for ln in lines if 'error' in ln])
status, _ = call('GET', v + '/images/' + IMAGE + '/json')
report('image_inspect_after', status=status)

name = 'sandbox-%08x' % (int(time.time() * 1e6) & 0xffffffff)
status, out = call('POST', v + '/containers/create?name=' + name, {
    'Image': IMAGE, 'Tty': True, 'OpenStdin': True, 'StdinOnce': False, 'AttachStdin': False,
    'AttachStdout': False, 'AttachStderr': False, 'NetworkDisabled': False, 'WorkingDir': '/sandbox',
    'HostConfig': {'Memory': 4294967296, 'NetworkMode': 'bridge', 'CpuQuota': 200000, 'CpuPeriod': 100000},
    'NetworkingConfig': {'bridge': None}})
cid = json.loads(out).get('Id')
report('create', status=status, id=cid)
status, out = call('GET', v + '/containers/' + cid + '/json')
info = json.loads(out)
report('inspect', status=status, labels=info['Config']['Labels'],
       host={k: info['HostConfig'].get(k) for k in ('Memory', 'MemorySwap', 'NanoCpus', 'CpuQuota', 'PidsLimit',
                                                  'Init', 'Privileged', 'NetworkMode')})
status, _ = call('POST', v + '/containers/' + cid + '/start')
report('start', status=status)


def exec_run(cmd):
    status, out = call('POST', v + '/containers/' + cid + '/exec', {
        'User': '', 'Privileged': False, 'Tty': False, 'AttachStdin': False, 'AttachStdout': True,
        'AttachStderr': True, 'Cmd': cmd})
    eid = json.loads(out)['Id']
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    s.settimeout(60)
    s.connect(SOCK)
    body = b'{"Tty": false, "Detach": false}'
    s.sendall(b'POST ' + (v + '/exec/' + eid + '/start').encode() + b' HTTP/1.1\r\nHost: docker\r\n'
              b'Content-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n'
              b'Content-Length: ' + str(len(body)).encode() + b'\r\n\r\n' + body)
    f = s.makefile('rb')
    status_line = f.readline().decode()
    while f.readline() not in (b'\r\n', b''):
        pass
    streams = {1: b'', 2: b''}
    while True:
        head = f.read(8)
        if len(head) < 8:
            break
        kind, size = head[0], struct.unpack('>I', head[4:])[0]
        streams[kind] = streams.get(kind, b'') + f.read(size)
    s.close()
    _, out = call('GET', v + '/exec/' + eid + '/json')
    return status_line.split()[1], json.loads(out)['ExitCode'], streams[1].decode(), streams[2].decode()


upgrade, code, _, _ = exec_run(['mkdir', '-p', '--', '/tmp'])
report('exec_mkdir', upgrade=upgrade, exit=code)

script = b'def add(a, b):\n    return a + b\n\nassert add(2, 3) == 5\nprint("sandbox-python-ok", add(40, 2))\n'
buf = io.BytesIO()
with tarfile.open(fileobj=buf, mode='w') as tar:
    info = tarfile.TarInfo('exec_script_l3.py')
    info.size = len(script)
    tar.addfile(info, io.BytesIO(script))
status, _ = call('PUT', v + '/containers/' + cid + '/archive?path=/tmp', raw=buf.getvalue(), ctype='application/x-tar')
report('archive_put', status=status)

upgrade, code, out, err = exec_run(['timeout', '-s', 'TERM', '-k', '5s', '4.0s', 'sh', '-c', 'python /tmp/exec_script_l3.py'])
report('exec_python', upgrade=upgrade, exit=code, stdout=out, stderr=err)
upgrade, code, out, err = exec_run(['sh', '-c', 'python -c "assert 1 == 2"'])
report('exec_python_failing', upgrade=upgrade, exit=code, stderr=err)

status, out = call('GET', v + '/containers/json?all=1')
report('list', status=status, ids=[c['Id'] for c in json.loads(out)])

t0 = time.time()
status, _ = call('POST', v + '/containers/' + cid + '/stop?t=10')
report('stop', status=status, seconds=round(time.time() - t0, 2))
status, _ = call('DELETE', v + '/containers/' + cid + '?v=False&link=False&force=True')
report('delete', status=status)
