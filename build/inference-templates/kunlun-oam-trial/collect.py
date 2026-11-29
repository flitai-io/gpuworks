#!/usr/bin/env python3
"""Collect one GPUWorks rank on the local Linux node without changing it."""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import resource
import stat
import subprocess
import tempfile
from xml.etree import ElementTree

LIMIT = 2 * 1024 * 1024
EVENT = re.compile(r'\b(?:BKCL|XCCL|GLOO|XDR|RDMA|OOM|out of memory|Traceback|[A-Za-z]+Error|graph capture|graph replay|loading weights|application startup complete|worker died|timed? out)\b', re.I)
RANK = re.compile(r'\brank[= :_-]*(\d+)\b', re.I)
FLAGS = {'--tensor-parallel-size', '--pipeline-parallel-size', '--data-parallel-size',
         '--nnodes', '--node-rank', '--master-addr', '--master-port', '--distributed-executor-backend'}
ENV = {'BKCL_RDMA_NICS', 'BKCL_SOCKET_IFNAME', 'GLOO_SOCKET_IFNAME', 'VLLM_HOST_IP',
       'CUDA_VISIBLE_DEVICES', 'XPU_VISIBLE_DEVICES'}


def read(args):
    # Bound output even when a driver CLI stalls or a single log line is huge.
    with tempfile.TemporaryFile() as tmp:
        def cap_output():
            resource.setrlimit(resource.RLIMIT_FSIZE, (LIMIT + 1, LIMIT + 1))
        try:
            p = subprocess.run(args, stdin=subprocess.DEVNULL, stdout=tmp, stderr=subprocess.STDOUT,
                               timeout=15, preexec_fn=cap_output, check=False)
            status = 'ok' if p.returncode == 0 else f'exit {p.returncode}'
        except (OSError, subprocess.TimeoutExpired) as exc:
            status = type(exc).__name__
        tmp.seek(0)
        data = tmp.read(LIMIT + 1)
    if len(data) > LIMIT:
        status = 'truncated'
    return status, data[:LIMIT].decode(errors='replace')


def container_facts(info):
    config, host, state = info['Config'], info['HostConfig'], info['State']
    args = (config.get('Entrypoint') or []) + (config.get('Cmd') or [])
    flags = {}
    for i, arg in enumerate(args):
        key, sep, value = arg.partition('=')
        if key in FLAGS and (sep or i + 1 < len(args)):
            flags[key] = value if sep else args[i + 1]
    return dict(image_id=info.get('Image'), image=config.get('Image'), flags=flags,
                headless='--headless' in args, node=config['Labels'].get('gpuworks.node'),
                env={k: v for k, _, v in (s.partition('=') for s in config.get('Env') or []) if k in ENV},
                state={k: state.get(k) for k in ('Status','ExitCode','OOMKilled','StartedAt','FinishedAt')},
                devices=[d['PathOnHost'] for d in host.get('Devices') or []],
                ipc=host.get('IpcMode'), network=host.get('NetworkMode'))


def xdr_character_device(path, checks):
    try:
        return stat.S_ISCHR(os.lstat(path).st_mode)
    except FileNotFoundError:
        return False
    except OSError as exc:
        checks['xdr_device'] = type(exc).__name__
        return None


def collect(a):
    docker = ['docker', '--host', 'unix://' + a.socket]
    checks = {}
    def probe(name, cmd):
        checks[name], value = read(cmd)
        return value
    result = dict(utc=datetime.now(timezone.utc).isoformat(), instance=a.instance, deployment=a.deployment,
                  kernel=os.uname().release, checks=checks)
    result['xdr_character_device'] = xdr_character_device('/dev/xdrdrv', checks)
    xml = probe('xpu_identity', ['xpu-smi','-q','-x'])
    try:
        # Some driver releases emit a mismatched process_info close tag.
        xml = re.sub(r'<process_info>.*?</process_info>', lambda block:
                     re.sub(r'(<gpu_instance_id>[^<]*)</xpu_instance_id>', r'\1</gpu_instance_id>',
                            block[0]), xml, flags=re.S)
        doc = ElementTree.fromstring(xml)
        result['driver'] = doc.findtext('.//driver_version')
        result['cards'] = [dict(pci=x.get('id'), name=x.findtext('product_name'),
                                arch=x.findtext('product_architecture'), minor=x.findtext('minor_number'))
                           for x in doc.iter() if x.find('product_name') is not None]
        if not result['driver'] or not result['cards']:
            checks['xpu_identity'] = 'missing driver or cards'
    except ElementTree.ParseError:
        if checks['xpu_identity'] == 'ok':
            checks['xpu_identity'] = 'invalid XML'
    result['topology'] = probe('xpu_topology',['xpu-smi','topo','-m'])[:16384]
    result['rdma_ports'] = []
    for state in sorted(Path('/sys/class/infiniband').glob('*/ports/*/state')):
        try:
            result['rdma_ports'].append(dict(device=state.parents[2].name, port=state.parent.name,
                                             state=state.read_text().strip(),
                                             netdevs=sorted({p.read_text().strip() for p in
                                                            state.parent.glob('gid_attrs/ndevs/*')} - {''})))
        except OSError as exc:
            checks['rdma_ports'] = type(exc).__name__
    filters = ['--filter','label=gpuworks.instance='+a.instance,
               '--filter','label=gpuworks.deployment='+str(a.deployment)]
    ids = probe('find_container', docker + ['ps','-aq','--no-trunc',*filters]).splitlines()
    if checks['find_container'] != 'ok' or len(ids) != 1 or not re.fullmatch('[0-9a-f]{64}', ids[0]):
        if checks['find_container'] == 'ok':
            checks['find_container'] = 'no unique matching container'
        return result
    cid = ids[0]
    raw = probe('inspect', docker + ['inspect','--type','container',cid])
    if checks['inspect'] == 'ok':
        try:
            result['container'] = container_facts(json.loads(raw)[0])
        except (ValueError, IndexError, KeyError, TypeError):
            checks['inspect'] = 'invalid inspect response'
    log = probe('engine_log',docker+['logs','--timestamps','--since',f'{a.minutes}m','--tail','2000',cid])
    events = []
    for line in log.splitlines():
        matches = EVENT.findall(line)
        if matches:
            rank = RANK.search(line)
            stamp = re.match(r'^\d{4}-\d\d-\d\dT[\d:.]+Z', line)
            events.append(dict(time=stamp[0] if stamp else None, rank=rank[1] if rank else None,
                               signals=list(dict.fromkeys(
                                   'exception' if word.lower().endswith('error') else word for word in matches))))
    result['events'] = events
    if a.include_engine_log:
        result['engine_log'] = log
    return result


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--socket', required=True, help='absolute path to the existing local Docker socket')
    p.add_argument('--deployment', type=int, required=True)
    p.add_argument('--instance', required=True, help='instance UUID from GPUWorks')
    p.add_argument('--output', type=Path, required=True)
    p.add_argument('--minutes', type=int, default=60)
    p.add_argument('--include-engine-log', action='store_true', help='include actual log text for local review')
    a = p.parse_args()
    if not os.path.isabs(a.socket) or a.deployment <= 0 or not re.fullmatch('[a-zA-Z0-9_-]{1,128}',a.instance) or not 1 <= a.minutes <= 1440:
        p.error('use an absolute socket path, positive deployment ID, instance ID and 1–1440 minutes')
    data = collect(a)
    with os.fdopen(os.open(a.output, os.O_CREAT|os.O_EXCL|os.O_WRONLY,0o600),'w') as f:
        json.dump(data,f,indent=2,ensure_ascii=False)
        f.write('\n')
    print(a.output)
    return 0 if all(v=='ok' for v in data['checks'].values()) else 2


if __name__=='__main__':
    raise SystemExit(main())
