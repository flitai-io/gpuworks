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
import sys
import tempfile
from xml.etree import ElementTree

LIMIT = 2 * 1024 * 1024
EVENT = re.compile(r'\b(?:BKCL|XCCL|GLOO|XDR|RDMA|OOM|out of memory|Traceback|[A-Za-z]+Error|graph capture|graph replay|loading weights|application startup complete|worker died|timed? out)\b', re.I)
RANK = re.compile(r'\brank[= :_-]*(\d+)\b', re.I)
FLAGS = {'--tensor-parallel-size', '--pipeline-parallel-size', '--data-parallel-size',
         '--nnodes', '--node-rank', '--master-addr', '--master-port', '--distributed-executor-backend'}
# Only bounded numeric launch facts are exported from memory-related options.
NUMERIC_FLAGS = {'--max-num-seqs', '--gpu-memory-utilization', '--max-num-batched-tokens', '--max-model-len'}
MAMBA_LIMIT = re.compile(r'\bmax_num_seqs \(([0-9]{1,9})\) exceeds available Mamba cache blocks \(([0-9]{1,9})\)', re.I)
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


GRAPH_MODES = {'NONE', 'PIECEWISE', 'FULL', 'FULL_DECODE_ONLY', 'FULL_AND_PIECEWISE'}


def graph_request(value):
    try:
        config = json.loads(value)
    except (ValueError, RecursionError):
        return {'parsed': False}
    if not isinstance(config, dict):
        return {'parsed': False}
    facts = {}
    mode = config.get('cudagraph_mode')
    if isinstance(mode, str) and mode in GRAPH_MODES:
        facts['mode'] = mode
    sizes = config.get('cudagraph_capture_sizes')
    if isinstance(sizes, list) and len(sizes) <= 256 and all(type(n) is int and 0 < n <= 65536 for n in sizes):
        facts['capture_sizes'] = sizes
    return facts


def engine_startup_facts(log):
    facts = {}
    for line in log.splitlines():
        memory = re.search(r'Available KV cache memory: ([0-9]{1,5}\.[0-9]{1,4}) GiB\b', line)
        if memory:
            facts['available_kv_gib'] = float(memory[1])
        tokens = re.search(r'GPU KV cache size: ([0-9][0-9,]{0,18}) tokens\b', line)
        if tokens:
            facts['kv_capacity_tokens'] = int(tokens[1].replace(',', ''))
        if 'Initializing a V1 LLM engine' not in line:
            continue
        version = re.search(r'engine \(v([0-9]+(?:\.[0-9]+){1,3})\)', line)
        if version:
            facts['vllm_version'] = version[1]
        mode = re.search(r"""['"]?cudagraph_mode['"]?\s*[:=]\s*['"<]?(?:CUDAGraphMode\.)?([A-Z_]+)\b""", line)
        if mode and mode[1] in GRAPH_MODES:
            facts['initial_graph_mode'] = mode[1]
    return facts


def container_facts(info):
    config, host, state = info['Config'], info['HostConfig'], info['State']
    args = (config.get('Entrypoint') or []) + (config.get('Cmd') or [])
    flags = {}
    graph = {}
    seq_values = []
    for i, arg in enumerate(args):
        key, sep, value = arg.partition('=')
        key = key.replace('_', '-')
        if not sep:
            value = args[i + 1] if i + 1 < len(args) else ''
        if (key in FLAGS and value) or (key in NUMERIC_FLAGS and re.fullmatch(r'auto|[0-9]{1,12}(?:\.[0-9]{1,9})?', value)):
            flags[key] = value
            if key == '--max-num-seqs':
                seq_values.append(value)
        elif key == '--compilation-config':
            graph = graph_request(value)
    return dict(image_id=info.get('Image'), image=config.get('Image'), flags=flags,
                graph_requested=graph, max_num_seqs_arguments=seq_values,
                enforce_eager_requested='--enforce-eager' in args or '--enforce_eager' in args,
                headless='--headless' in args, node=(config.get('Labels') or {}).get('gpuworks.node'),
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


def mamba_diagnosis(log):
    # Keep numeric evidence only; exception lines can contain client data.
    for match in MAMBA_LIMIT.finditer(log):
        requested, blocks = map(int, match.groups())
        if requested <= blocks:
            continue
        action = (f'把最大活跃序列（--max-num-seqs）降到 {min(32, blocks)} 或更低，'
                  '核对各 rank 的实际命令和最小可用块数后重新部署。'
                  if blocks else '本次可用块数为 0。先核对空闲显存及各 rank 显存预算，重新规划后再部署。')
        return dict(code='MAMBA_CACHE_BLOCKS_INSUFFICIENT', max_num_seqs=requested,
                    available_blocks=blocks, action=action)


def startup_diagnosis(log, state):
    result = mamba_diagnosis(log)
    if result:
        result['summary'] = (f"Mamba 图捕获：最大活跃序列 {result['max_num_seqs']}，"
                             f"可用缓存块 {result['available_blocks']}。")
        return result
    if state.get('OOMKilled') is True:
        return dict(code='CONTAINER_OOM_KILLED', summary='Docker 报告容器被 OOM 终止。',
                    action='检查宿主内存、容器内存限制和同一时段的系统 OOM 事件。')
    if re.search(r'(?:OutOfMemoryError:|RuntimeError:)\s*(?:CUDA|XPU) out of memory', log, re.I):
        return dict(code='DEVICE_OUT_OF_MEMORY', summary='引擎报告设备显存分配失败。',
                    action='检查故障 rank 的空闲显存与其他占用，核对权重、KV、图捕获和批量预算。')
    if re.search(r'(?:BKCL|XCCL)[^\n]{0,80}\b(?:failed|timed out|timeout)\b', log, re.I):
        return dict(code='COLLECTIVE_FAILURE', summary='日志出现集合通信失败或超时。',
                    action='先找各 rank 最早的异常。若均无更早错误，再核对实际选卡、网口和 XDR/RDMA 配置。')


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
    result['engine_startup'] = engine_startup_facts(log)
    diagnosis = startup_diagnosis(log, result.get('container', {}).get('state', {}))
    if diagnosis:
        if diagnosis['code'] == 'MAMBA_CACHE_BLOCKS_INSUFFICIENT':
            seen = result.get('container', {}).get('max_num_seqs_arguments')
            if seen == []:
                diagnosis['argument_evidence'] = '容器 argv 未显式传入序列上限，请核对引擎默认值和镜像入口。'
            elif seen:
                diagnosis['argument_evidence'] = '容器 argv 中序列上限按出现顺序为 ' + ', '.join(seen) + '。'
        result['diagnosis'] = diagnosis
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
    p.add_argument('--explain', action='store_true', help='explain a pasted Web error from stdin without Docker')
    p.add_argument('--socket', help='absolute path to the existing local Docker socket')
    p.add_argument('--deployment', type=int)
    p.add_argument('--instance', help='instance UUID from GPUWorks')
    p.add_argument('--output', type=Path)
    p.add_argument('--minutes', type=int, default=60)
    p.add_argument('--include-engine-log', action='store_true', help='include actual log text for local review')
    a = p.parse_args()
    if a.explain:
        raw = sys.stdin.buffer.read(LIMIT + 1)
        if len(raw) > LIMIT:
            p.error('pasted error exceeds 2 MiB')
        diagnosis = startup_diagnosis(raw.decode(errors='replace'), {})
        if diagnosis:
            print(diagnosis['summary'] + diagnosis['action'])
            return 0
        print('未识别具体启动原因。请查看各 rank 的首条引擎异常，保留实际启动命令和控制端诊断包。')
        return 2
    if not (a.socket and a.deployment and a.instance and a.output):
        p.error('collection needs --socket, --deployment, --instance and --output')
    if not os.path.isabs(a.socket) or a.deployment <= 0 or not re.fullmatch('[a-zA-Z0-9_-]{1,128}',a.instance) or not 1 <= a.minutes <= 1440:
        p.error('use an absolute socket path, positive deployment ID, instance ID and 1–1440 minutes')
    data = collect(a)
    with os.fdopen(os.open(a.output, os.O_CREAT|os.O_EXCL|os.O_WRONLY,0o600),'w',encoding='utf-8') as f:
        json.dump(data,f,indent=2,ensure_ascii=False)
        f.write('\n')
    diagnosis = data.get('diagnosis')
    if diagnosis:
        print(diagnosis['summary'] + diagnosis['action'])
        if 'argument_evidence' in diagnosis:
            print(diagnosis['argument_evidence'])
    print(a.output)
    return 0 if all(v=='ok' for v in data['checks'].values()) else 2


if __name__=='__main__':
    raise SystemExit(main())
