#!/usr/bin/env python3
import argparse
import concurrent.futures
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import platform
import random
import secrets
import socket
import string
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

from benchmark_a_report import Report, dump_json


def error_text(error):
    text = str(error)
    key = os.environ.get('GPUWORKS_BENCHMARK_API_KEY')
    return text.replace(key, '[redacted]')[:2000] if key else text[:2000]


def headers():
    result = {'Content-Type': 'application/json'}
    key = os.environ.get('GPUWORKS_BENCHMARK_API_KEY')
    if key:
        result['Authorization'] = 'Bearer ' + key
    return result


class API:
    def __init__(self, args):
        self.args, self.tokenizer_routes = args, {}

    def json(self, path, payload=None, *, base_url=None):
        data = json.dumps(payload).encode() if payload is not None else None
        req = urllib.request.Request((base_url or self.args.base_url).rstrip('/') + path, data=data, headers=headers())
        with urllib.request.urlopen(req, timeout=self.args.timeout) as response:
            return json.load(response)

    def tokenize(self, operation, payload):
        routes = [self.tokenizer_routes[operation]] if operation in self.tokenizer_routes else [f'/{operation}', f'/v1/{operation}']
        for index, route in enumerate(routes):
            try:
                base_url = getattr(self.args, 'tokenizer_base_url', None)
                value = self.json(route, payload, base_url=base_url) if base_url else self.json(route, payload)
                self.tokenizer_routes[operation] = route
                return value
            except urllib.error.HTTPError as error:
                if error.code not in (404, 405) or index == len(routes) - 1:
                    raise

    def inspect(self, manifest):
        if not self.args.model:
            models = self.json('/v1/models').get('data', [])
            if len(models) != 1:
                raise RuntimeError('Specify --model when /v1/models does not return exactly one model')
            self.args.model = models[0]['id']
        manifest['model'] = self.args.model
        try:
            if getattr(self.args, 'decode_base_url', None):
                actual = self.inspect_pd(manifest)
            else:
                info = self.json('/server_info?config_format=json')
                config = info.get('vllm_config', {})
                if isinstance(config, str):
                    config = json.loads(config)
                fields = {
                    'model_config': ('model', 'served_model_name', 'tokenizer', 'revision', 'dtype', 'quantization', 'max_model_len'),
                    'parallel_config': ('tensor_parallel_size', 'pipeline_parallel_size', 'data_parallel_size', 'enable_expert_parallel'),
                    'scheduler_config': ('max_num_seqs', 'max_num_batched_tokens', 'enable_chunked_prefill'),
                    'cache_config': ('enable_prefix_caching', 'cache_dtype', 'gpu_memory_utilization', 'block_size'),
                    'speculative_config': ('method', 'num_speculative_tokens'),
                }
                snapshot = {name: {k: config[name].get(k) for k in keys} if isinstance(config.get(name), dict) else None
                            for name, keys in fields.items()}
                manifest['server_snapshot'] = snapshot
                actual = (snapshot.get('scheduler_config') or {}).get('max_num_seqs')
        except (OSError, ValueError, TypeError) as error:
            manifest['server_snapshot_error'] = error_text(error)
            actual = None
        declared = self.args.server_max_num_seqs
        manifest['server_max_num_seqs_declared'] = declared
        manifest['server_max_num_seqs'] = actual if actual is not None else declared
        manifest['server_max_num_seqs_source'] = 'runtime' if actual is not None else ('user_declared' if declared is not None else 'unknown')
        if actual is not None and declared is not None and actual != declared:
            manifest['warnings'].append(f'Declared max_num_seqs={declared}, runtime={actual}; report uses runtime')

    def inspect_pd(self, manifest):
        fields = ('model_path', 'served_model_name', 'tp_size', 'dp_size', 'attn_dp_size', 'attn_cp_size',
                  'ep_size', 'dtype', 'quantization', 'enable_dp_attention',
                  'enable_dp_lm_head', 'enable_prefill_cp', 'cp_strategy', 'disaggregation_mode',
                  'disaggregation_transfer_backend', 'kv_cache_dtype', 'mem_fraction_static',
                  'context_length', 'max_running_requests', 'chunked_prefill_size', 'max_prefill_tokens',
                  'speculative_algorithm',
                  'speculative_dspark_block_size', 'moe_runner_backend', 'moe_a2a_backend',
                  'cuda_graph_backend_prefill', 'disable_prefill_cuda_graph', 'disable_decode_cuda_graph',
                  'enable_decoder_swa_bounded_replay', 'disable_radix_cache')
        snapshots = {}
        for role in ('prefill', 'decode'):
            base_url = getattr(self.args, role + '_base_url')
            try:
                info = self.json('/get_server_info', base_url=base_url)
                if not isinstance(info, dict):
                    raise ValueError('Server info must be a JSON object')
                config = info.get('server_args', info)
                if isinstance(config, str):
                    config = json.loads(config)
                if not isinstance(config, dict):
                    raise ValueError('Server arguments must be a JSON object')
                snapshots[role] = {'base_url': base_url, 'server_args': {key: config.get(key) for key in fields}}
            except (OSError, ValueError, TypeError) as error:
                snapshots[role] = {'base_url': base_url, 'inspection_error': error_text(error)}
        manifest['pd_server_snapshots'] = snapshots
        return (snapshots.get('decode', {}).get('server_args') or {}).get('max_running_requests')


def stream_request(args, prompt, target, record, start_gate=None):
    payload = {'model': args.model, 'messages': [{'role': 'user', 'content': prompt}],
               'max_tokens': target, 'stream': True, 'stream_options': {'include_usage': True},
               'temperature': 0, 'seed': args.sampling_seed}
    if args.ignore_eos:
        payload.update(ignore_eos=True, min_tokens=target)
    if args.spec_stats != 'off':
        payload['return_spec_tokens_details'] = True
    req = urllib.request.Request(args.base_url.rstrip('/') + '/v1/chat/completions',
                                 data=json.dumps(payload).encode(), headers=headers())
    record.update(sent=False, done=False, valid=False, first=None, first_content=None, last=None,
                  chunks=0, chunk_gaps=[], input_tokens=None, output_tokens=None, cached_tokens=None,
                  spec_tokens_details=None, error=None)
    try:
        if start_gate:
            start_gate.wait(timeout=min(60, args.timeout))
        record.update(start=time.monotonic(), started_at_utc=datetime.now(timezone.utc).isoformat(), sent=True)
        with urllib.request.urlopen(req, timeout=args.timeout) as response:
            record['http_status'] = response.status
            for line in response:
                line = line.decode('utf-8').strip()
                if not line.startswith('data:'):
                    continue
                data = line[5:].strip()
                if data == '[DONE]':
                    record['done'] = True
                    break
                event = json.loads(data)
                if not isinstance(event, dict):
                    raise ValueError('SSE data must be a JSON object')
                if event.get('error'):
                    raise RuntimeError(event['error'])
                record['response_id'] = event.get('id', record.get('response_id'))
                choices = event.get('choices') or []
                delta = choices[0].get('delta', {}) if choices else {}
                now = time.monotonic()
                if delta.get('content') or delta.get('reasoning_content') or delta.get('reasoning'):
                    if record['first'] is None:
                        record['first'] = now
                    if record['last'] is not None:
                        record['chunk_gaps'].append(now - record['last'])
                    record['last'], record['chunks'] = now, record['chunks'] + 1
                if delta.get('content') and record['first_content'] is None:
                    record['first_content'] = now
                if choices and choices[0].get('finish_reason'):
                    record['finish_reason'] = choices[0]['finish_reason']
                if isinstance(event.get('usage'), dict):
                    usage = event['usage']
                    record.update(usage=usage, input_tokens=usage.get('prompt_tokens'), output_tokens=usage.get('completion_tokens'),
                                  reasoning_tokens=(usage.get('completion_tokens_details') or {}).get('reasoning_tokens'),
                                  cached_tokens=(usage.get('prompt_tokens_details') or {}).get('cached_tokens'))
                    if record['cached_tokens'] is None:
                        record['cached_tokens'] = usage.get('cached_tokens')
                details = (event.get('sglext') or {}).get('spec_tokens_details')
                if isinstance(details, dict):
                    record['spec_tokens_details'] = details
        if not record['done']:
            raise RuntimeError('SSE stream ended without [DONE]')
    except urllib.error.HTTPError as error:
        record.update(http_status=error.code, error=error_text(error) + ': ' + error_text(error.read(2048).decode('utf-8', errors='replace')))
    except (OSError, ValueError, RuntimeError, TypeError, KeyError, IndexError, AttributeError, threading.BrokenBarrierError) as error:
        record['error'] = error_text(error)
    finally:
        record['end'] = time.monotonic()
    return record


def validate(record, args, expected_input=None, expected_output=None, enforce_cache=True):
    errors = []
    inputs, output = record.get('input_tokens'), record.get('output_tokens')
    if not isinstance(inputs, int) or inputs <= 0 or not isinstance(output, int) or output <= 0:
        errors.append('Missing positive actual token usage; no token estimates are used')
    if expected_input is not None and inputs != expected_input:
        errors.append(f'Input tokens expected={expected_input}, actual={inputs}')
    if expected_output is not None and args.ignore_eos and output != expected_output:
        errors.append(f'Output tokens expected={expected_output}, actual={output}')
    cached = record.get('cached_tokens')
    if cached is not None and (not isinstance(cached, int) or cached < 0 or not isinstance(inputs, int) or cached > inputs):
        errors.append('Invalid cached token count')
        record['cached_tokens'] = None
    if enforce_cache and args.cache_policy == 'require-zero' and record.get('cached_tokens') != 0:
        errors.append('Zero-cache policy failed: cached_tokens=' + str(record.get('cached_tokens')))
    details = record.get('spec_tokens_details')
    keys = ('spec_num_proposed_drafts', 'spec_num_correct_drafts', 'spec_verify_ct')
    if details is not None and (any(not isinstance(details.get(k), int) or details[k] < 0 for k in keys)
                                or details.get('spec_num_correct_drafts', 0) > details.get('spec_num_proposed_drafts', 0)):
        record['spec_stats_warning'] = 'Incomplete or invalid speculative decoding counters'
        record['spec_tokens_details'] = None
    if args.spec_stats == 'required' and (not record.get('spec_tokens_details') or record['spec_tokens_details'].get('spec_num_proposed_drafts', 0) <= 0):
        errors.append('Required nonzero speculative decoding counters are missing')
    record['validation_errors'] = errors
    record['valid'] = bool(record.get('done')) and not record.get('error') and not errors
    return record


def prompt_text(length, seed):
    rng = random.Random(seed)
    alphabet = string.ascii_letters + string.digits
    return ''.join(rng.choice(alphabet) for _ in range(length * 4))


def prepare(api, args, case, phase, run, root_seed, overhead, raw):
    prompts, records = [], []
    stem = f"{case['point']}-{phase}-r{run}"
    for index in range(case['batch_size']):
        material = f"{root_seed}|{case['point']}|{phase}|{run}|{index}".encode()
        seed = int.from_bytes(hashlib.sha256(material).digest()[:8], 'big')
        text = prompt_text(case['input_target'], seed)
        tokens = api.tokenize('tokenize', {'model': args.model, 'prompt': text, 'add_special_tokens': False})['tokens']
        target = case['input_target'] - overhead
        if target <= 0 or len(tokens) < target:
            raise RuntimeError('Target input is too short or generated text has too few tokens')
        decoded = api.tokenize('detokenize', {'model': args.model, 'tokens': tokens[:target]})
        text = decoded.get('text', decoded.get('prompt'))
        if not isinstance(text, str):
            raise RuntimeError('Detokenize response must contain text or prompt')
        check = api.tokenize('tokenize', {'model': args.model, 'prompt': text, 'add_special_tokens': False})['tokens']
        if len(check) != target:
            raise RuntimeError('Exact token round-trip mismatch')
        prompts.append(text)
        records.append({'point': case['point'], 'phase': phase, 'run': run, 'request_index': index,
                        'seed': seed, 'prompt_sha256': hashlib.sha256(text.encode()).hexdigest(),
                        'input_target': case['input_target'], 'output_target': case['output_target']})
    if args.save_prompts:
        (raw / (stem + '-prompts.jsonl')).write_text(''.join(json.dumps({'prompt': p}) + '\n' for p in prompts), encoding='utf-8')
    return stem, prompts, records


def not_sent_run(case, phase, run, reason):
    records = [{'point': case['point'], 'phase': phase, 'run': run, 'request_index': index,
                'input_target': case['input_target'], 'output_target': case['output_target'],
                'sent': False, 'done': False, 'valid': False, 'error': reason}
               for index in range(case['batch_size'])]
    return {'stem': f"{case['point']}-{phase}-r{run}", 'point': case['point'], 'case': dict(case),
            'phase': phase, 'run': run, 'window_start': None, 'measured_seconds': 0, 'requests': records}


def run_batch(api, args, case, phase, run, root_seed, overhead, raw):
    stem = f"{case['point']}-{phase}-r{run}"
    try:
        stem, prompts, records = prepare(api, args, case, phase, run, root_seed, overhead, raw)
    except (OSError, ValueError, RuntimeError, KeyError, TypeError) as error:
        return not_sent_run(case, phase, run, 'Input preparation: ' + error_text(error))
    gate = threading.Barrier(case['batch_size'])
    start = time.monotonic()
    with concurrent.futures.ThreadPoolExecutor(max_workers=case['batch_size']) as pool:
        futures = []
        for prompt, record in zip(prompts, records):
            record['scheduled'] = start
            futures.append(pool.submit(stream_request, args, prompt, case['output_target'], record, gate))
        records = [f.result() for f in futures]
    finished = time.monotonic()
    for record in records:
        validate(record, args, case['input_target'], case['output_target'], phase == 'measure')
    return {'stem': stem, 'point': case['point'], 'case': dict(case), 'phase': phase, 'run': run,
            'window_start': start, 'window_end': finished, 'measured_seconds': finished - start,
            'requests': records}


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description='Fresh random exact-token burst benchmark; no server configuration changes')
    parser.add_argument('--base-url', default='http://127.0.0.1:30000')
    parser.add_argument('--tokenizer-base-url', help='Separate native tokenizer endpoint; defaults to the prefill endpoint in PD mode')
    parser.add_argument('--prefill-base-url', help='Native prefill endpoint for runtime configuration evidence')
    parser.add_argument('--decode-base-url', help='Native decode endpoint for runtime configuration evidence')
    parser.add_argument('--model', help='Auto-detected if /v1/models returns exactly one model')
    parser.add_argument('--batch-sizes', nargs='+', type=int, default=[1])
    parser.add_argument('--input-lengths', nargs='+', type=int, default=[100000])
    parser.add_argument('--output-lengths', nargs='+', type=int, default=[220])
    parser.add_argument('--runs', type=int, default=3)
    parser.add_argument('--warmup-runs', type=int, default=1, help='Unmeasured warmup rounds per input/output/concurrency point')
    parser.add_argument('--ignore-eos', action=argparse.BooleanOptionalAction, default=True)
    parser.add_argument('--cache-policy', choices=['require-zero', 'report'], default='require-zero')
    parser.add_argument('--spec-stats', choices=['off', 'optional', 'required'], default='off')
    parser.add_argument('--server-max-num-seqs', type=int, help='Declared report value only; runtime value takes precedence')
    parser.add_argument('--timeout', type=float, default=3600, help='Socket I/O timeout, not an overall request deadline')
    parser.add_argument('--seed', type=int, help='Input generator seed; default is a fresh random run seed')
    parser.add_argument('--sampling-seed', type=int, default=20261021)
    parser.add_argument('--save-prompts', action=argparse.BooleanOptionalAction, default=True)
    parser.add_argument('--output-dir', type=Path, required=True)
    args = parser.parse_args(argv)
    if min(args.batch_sizes + args.input_lengths + args.output_lengths + [args.runs]) < 1 or args.warmup_runs < 0 or args.timeout <= 0:
        parser.error('Lengths, concurrency, runs and timeout must be positive; warmup-runs must be nonnegative')
    if args.server_max_num_seqs is not None and args.server_max_num_seqs < 1:
        parser.error('server-max-num-seqs must be positive')
    for values in (args.batch_sizes, args.input_lengths, args.output_lengths):
        if len(values) != len(set(values)):
            parser.error('Duplicate points are not allowed')
    if bool(args.prefill_base_url) != bool(args.decode_base_url):
        parser.error('Specify both prefill-base-url and decode-base-url for PD mode')
    args.tokenizer_base_url = args.tokenizer_base_url or args.prefill_base_url
    for name in ('base_url', 'tokenizer_base_url', 'prefill_base_url', 'decode_base_url'):
        if not getattr(args, name):
            continue
        url = urllib.parse.urlsplit(getattr(args, name))
        if url.scheme not in ('http', 'https') or not url.hostname or url.username or url.password or url.query or url.fragment:
            parser.error(name.replace('_', '-') + ' must be an HTTP(S) URL without credentials, query or fragment')
    return args


def main(argv=None):
    args = parse_args(argv)
    directory = args.output_dir
    directory.mkdir(parents=True, exist_ok=False)
    raw = directory / 'raw'
    raw.mkdir()
    root_seed = args.seed if args.seed is not None else secrets.randbits(64)
    manifest = {**vars(args), 'output_dir': str(directory), 'seed': root_seed, 'schema_version': 2,
                'state': 'starting', 'warnings': [], 'started_at_utc': datetime.now(timezone.utc).isoformat(),
                'client_host': socket.gethostname(), 'python': platform.python_version(),
                'input_generation': 'random ASCII, exact service tokenizer round-trip; fresh derived seed per request and phase',
                'aggregation': 'pooled valid-request percentiles; token totals / sum of measured batch windows',
                'ttft': 'first nonempty reasoning or content SSE chunk; includes HTTP/engine waiting after send',
                'tpot': '(last output chunk - first output chunk)/(actual completion tokens - 1); unobservable samples are null',
                'chunk_gap': 'interval between nonempty SSE chunks, not guaranteed per-token ITL',
                'e2e': 'send to end of SSE; last_output is reported separately',
                'throughput': 'valid token totals / measured windows including failed-request waiting; observed totals also reported',
                'cache': 'server unchanged; require-zero rejects nonzero and unknown cached_tokens from measured samples',
                'phase_rates': 'prefill/decode rates use client wall windows, not GPU kernel phase timings',
                'small_sample_warning': 'P99 has fewer than 100 observable TTFT samples; tail estimates are unstable',
                'timeout_semantics': 'per socket operation', 'retry_policy': 'none',
                'script_sha256': hashlib.sha256(Path(__file__).read_bytes()).hexdigest()}
    helper = Path(__file__).with_name('benchmark_xlsx.py')
    manifest['excel_writer_sha256'] = hashlib.sha256(helper.read_bytes()).hexdigest()
    report = Report(directory, manifest)
    api = API(args)
    exit_code = 0
    try:
        api.inspect(manifest)
        calibration = prompt_text(16, root_seed)
        tokens = api.tokenize('tokenize', {'model': args.model, 'prompt': calibration, 'add_special_tokens': False})['tokens']
        calibration_args = argparse.Namespace(**{**vars(args), 'spec_stats': 'off'})
        record = stream_request(calibration_args, calibration, 1, {'phase': 'calibration'})
        validate(record, calibration_args, enforce_cache=False)
        if record.get('error') or record['validation_errors']:
            raise RuntimeError('Calibration failed: ' + str(record.get('error') or record['validation_errors']))
        overhead = record['input_tokens'] - len(tokens)
        manifest['chat_template_overhead'] = overhead
        dump_json(raw / 'calibration.json', record)
        report.save()
        for length in args.input_lengths:
            for output in args.output_lengths:
                for batch in args.batch_sizes:
                    case = {'point': f'b{batch}-i{length}-o{output}', 'batch_size': batch,
                            'input_target': length, 'output_target': output,
                            'server_max_num_seqs': manifest['server_max_num_seqs'],
                            'server_max_num_seqs_source': manifest['server_max_num_seqs_source'],
                            'warmup_rounds': args.warmup_runs, 'warmup_verified': False}
                    warmup_ok = True
                    max_length = ((manifest.get('server_snapshot') or {}).get('model_config') or {}).get('max_model_len')
                    for phase, repeats in [('warmup', args.warmup_runs), ('measure', args.runs)]:
                        for run in range(1, repeats + 1):
                            if max_length is not None and length + output > max_length:
                                result = not_sent_run(case, phase, run, f'Input plus output exceeds runtime max_model_len={max_length}')
                            elif phase == 'measure' and not warmup_ok:
                                result = not_sent_run(case, phase, run, 'Skipped because same-shape warmup failed')
                            else:
                                result = run_batch(api, args, case, phase, run, root_seed, overhead, raw)
                            manifest['tokenizer_routes'] = dict(api.tokenizer_routes)
                            valid = sum(r.get('valid', False) for r in result['requests'])
                            if phase == 'warmup':
                                warmup_ok = warmup_ok and valid == batch
                                case['warmup_verified'] = warmup_ok and run == repeats
                            result['case'] = dict(case)
                            report.add(result)
                            print(f"{result['stem']}: valid={valid}/{batch}", flush=True)
                            if valid != batch:
                                exit_code = 2
        manifest['state'] = 'completed' if exit_code == 0 else 'completed_with_errors'
    except (OSError, ValueError, RuntimeError, KeyError) as error:
        report.errors.append({'phase': 'preflight_or_run', 'error': error_text(error)})
        manifest.update(state='failed', fatal_error=error_text(error))
        exit_code = 2
    except KeyboardInterrupt:
        manifest['state'] = 'interrupted'
        exit_code = 130
    finally:
        manifest['finished_at_utc'] = datetime.now(timezone.utc).isoformat()
        report.save()
    print(f"{manifest['state']}: {directory / 'gpuworks-benchmark.xlsx'}", flush=True)
    return exit_code


if __name__ == '__main__':
    raise SystemExit(main())
