import json
import math
import statistics
from pathlib import Path

from benchmark_xlsx import write_xlsx


SUMMARY_COLUMNS = [
    'point', 'batch_size', 'input_target', 'output_target', 'runs', 'warmup_rounds', 'warmup_verified',
    'planned_requests', 'sent_requests', 'valid_requests', 'invalid_requests',
    'transport_failed_requests', 'not_sent_requests', 'success_rate',
    'server_max_num_seqs', 'server_max_num_seqs_source', 'measured_seconds',
    'input_tokens_mean', 'input_tokens_min', 'input_tokens_max',
    'output_tokens_mean', 'output_tokens_min', 'output_tokens_max',
    'request_throughput_rps', 'output_throughput_tok_s', 'total_throughput_tok_s',
    'observed_output_throughput_tok_s', 'usage_reported_requests',
    'prefill_window_input_tok_s', 'decode_window_output_tok_s',
    *[f'{metric}_ms_{stat}' for metric in
      ('ttft', 'first_content', 'tpot', 'chunk_gap', 'e2e', 'last_output')
      for stat in ('mean', 'p50', 'p90', 'p99')],
    'ttft_samples', 'tpot_samples', 'chunk_gap_samples',
    'tpot_excluded_single_token', 'tpot_excluded_single_chunk', 'small_sample_warning',
    'cache_reported_requests', 'cache_unknown_requests', 'cache_hit_requests',
    'cache_report_coverage', 'cached_tokens', 'cache_reported_input_tokens',
    'cache_token_ratio', 'spec_reported_requests', 'draft_tokens',
    'accepted_draft_tokens', 'spec_verify_count', 'spec_acceptance_rate',
    'spec_accept_length',
]
REQUEST_COLUMNS = [
    'point', 'phase', 'run', 'request_index', 'seed', 'response_id', 'sent',
    'done', 'valid', 'http_status', 'error', 'validation_errors', 'input_target',
    'output_target', 'input_tokens', 'output_tokens', 'reasoning_tokens',
    'cached_tokens', 'finish_reason', 'chunks', 'ttft_ms', 'first_content_ms',
    'tpot_ms', 'e2e_ms', 'last_output_ms', 'client_wait_ms',
]


def stats(values):
    values = sorted(v for v in values if v is not None)
    return {'mean': statistics.mean(values) if values else None,
            **{f'p{p}': values[math.ceil(len(values) * p / 100) - 1] if values else None
               for p in (50, 90, 99)}}


def request_metrics(record):
    start, first, last = (record.get(k) for k in ('start', 'first', 'last'))
    output = record.get('output_tokens')
    def elapsed(end, begin=start):
        return (end - begin) * 1000 if end is not None and begin is not None else None
    return {
        'ttft_ms': elapsed(first), 'first_content_ms': elapsed(record.get('first_content')),
        'last_output_ms': elapsed(last), 'e2e_ms': elapsed(record.get('end')),
        'client_wait_ms': elapsed(start, record.get('scheduled')),
        'tpot_ms': (last - first) * 1000 / (output - 1)
        if output and output > 1 and record.get('chunks', 0) > 1
        and first is not None and last is not None else None,
    }


def aggregate(runs):
    records = [r for run in runs for r in run['requests']]
    valid = [r for r in records if r.get('valid')]
    sent = [r for r in records if r.get('sent')]
    measured = sum(run['measured_seconds'] for run in runs)
    result = {
        'runs': len(runs), 'planned_requests': len(records), 'sent_requests': len(sent),
        'valid_requests': len(valid), 'not_sent_requests': len(records) - len(sent),
        'transport_failed_requests': sum(not r.get('done') for r in sent),
        'invalid_requests': sum(bool(r.get('done')) and not r.get('valid') for r in sent),
        'success_rate': len(valid) / len(sent) if sent else None,
        'measured_seconds': measured,
    }
    inputs = sum(r['input_tokens'] for r in valid)
    outputs = sum(r['output_tokens'] for r in valid)
    usage_records = [r for r in sent if r.get('output_tokens') is not None]
    result.update(
        request_throughput_rps=len(valid) / measured if measured else None,
        output_throughput_tok_s=outputs / measured if measured else None,
        total_throughput_tok_s=(inputs + outputs) / measured if measured else None,
        observed_output_throughput_tok_s=sum(r['output_tokens'] for r in usage_records) / measured if measured else None,
        usage_reported_requests=len(usage_records),
    )
    for name in ('input_tokens', 'output_tokens'):
        values = [r[name] for r in valid]
        result.update({f'{name}_mean': statistics.mean(values) if values else None,
                       f'{name}_min': min(values) if values else None,
                       f'{name}_max': max(values) if values else None})
    timings = [request_metrics(r) for r in valid]
    for name in ('ttft', 'first_content', 'tpot', 'e2e', 'last_output'):
        result.update({f'{name}_ms_{k}': v for k, v in stats([t[name + '_ms'] for t in timings]).items()})
    gaps = [gap * 1000 for r in valid for gap in r.get('chunk_gaps', [])]
    result.update({f'chunk_gap_ms_{k}': v for k, v in stats(gaps).items()})
    ttft_samples = sum(t['ttft_ms'] is not None for t in timings)
    result.update(
        ttft_samples=ttft_samples, tpot_samples=sum(t['tpot_ms'] is not None for t in timings),
        chunk_gap_samples=len(gaps), small_sample_warning=ttft_samples < 100,
        tpot_excluded_single_token=sum(r['output_tokens'] <= 1 for r in valid),
        tpot_excluded_single_chunk=sum(r['output_tokens'] > 1 and r.get('chunks', 0) <= 1 for r in valid),
    )
    reported = [r for r in sent if r.get('cached_tokens') is not None and r.get('input_tokens') is not None]
    cache_inputs = sum(r['input_tokens'] for r in reported)
    cached = sum(r['cached_tokens'] for r in reported)
    result.update(
        cache_reported_requests=len(reported), cache_unknown_requests=len(sent) - len(reported),
        cache_hit_requests=sum(r['cached_tokens'] > 0 for r in reported),
        cache_report_coverage=len(reported) / len(sent) if sent else None,
        cached_tokens=cached if reported else None,
        cache_reported_input_tokens=cache_inputs if reported else None,
        cache_token_ratio=cached / cache_inputs if cache_inputs else None,
    )
    details = [r['spec_tokens_details'] for r in sent if isinstance(r.get('spec_tokens_details'), dict)]
    proposed = sum(d.get('spec_num_proposed_drafts', 0) for d in details)
    accepted = sum(d.get('spec_num_correct_drafts', 0) for d in details)
    verifies = sum(d.get('spec_verify_ct', 0) for d in details)
    result.update(
        spec_reported_requests=len(details), draft_tokens=proposed if details else None,
        accepted_draft_tokens=accepted if details else None, spec_verify_count=verifies if details else None,
        spec_acceptance_rate=accepted / proposed if proposed else None,
        spec_accept_length=1 + accepted / verifies if verifies else None,
    )
    prefill_seconds = decode_seconds = prefill_tokens = decode_tokens = 0
    for run in runs:
        timed = [r for r in run['requests'] if r.get('valid') and r.get('first') is not None and r.get('last') is not None]
        if not timed or run.get('window_start') is None:
            continue
        prefill_seconds += max(r['first'] for r in timed) - run['window_start']
        decode_seconds += max(r['last'] for r in timed) - min(r['first'] for r in timed)
        prefill_tokens += sum(r['input_tokens'] for r in timed)
        decode_tokens += sum(r['output_tokens'] - 1 for r in timed)
    result.update(prefill_window_input_tok_s=prefill_tokens / prefill_seconds if prefill_seconds > 0 else None,
                  decode_window_output_tok_s=decode_tokens / decode_seconds if decode_seconds > 0 else None)
    return result


def dump_json(path, value):
    temporary = path.with_suffix(path.suffix + '.tmp')
    temporary.write_text(json.dumps(value, ensure_ascii=False, indent=2, allow_nan=False), encoding='utf-8')
    temporary.replace(path)


class Report:
    def __init__(self, directory, manifest):
        self.directory, self.manifest, self.runs, self.errors = directory, manifest, [], []

    def add(self, run):
        self.runs.append(run)
        dump_json(self.directory / 'raw' / (run['stem'] + '.json'), run)
        self.save()

    def save(self):
        summary, run_rows, requests, warmup = [], [], [], []
        formal = [r for r in self.runs if r['phase'] == 'measure']
        for point in dict.fromkeys(r['point'] for r in formal):
            group = [r for r in formal if r['point'] == point]
            summary.append({**group[0]['case'], **aggregate(group)})
        errors = list(self.errors)
        for run in self.runs:
            rows = [{**r, **request_metrics(r), 'seed': str(r['seed']) if r.get('seed') is not None else None,
                     'validation_errors': '; '.join(r.get('validation_errors', []))}
                    for r in run['requests']]
            (requests if run['phase'] == 'measure' else warmup).extend(rows)
            if run['phase'] == 'measure':
                run_rows.append({**run['case'], **aggregate([run]), 'run': run['run']})
            for r in rows:
                if r.get('error') or r.get('validation_errors'):
                    errors.append({k: r.get(k) for k in ('point', 'phase', 'run', 'request_index', 'http_status', 'error', 'validation_errors')})
        config = [{'key': k, 'value': json.dumps(v, ensure_ascii=False) if isinstance(v, (dict, list)) else (str(v) if k == 'seed' else v)}
                  for k, v in self.manifest.items()]
        write_xlsx(self.directory / 'gpuworks-benchmark.xlsx', [
            ('Summary', SUMMARY_COLUMNS, summary), ('Runs', SUMMARY_COLUMNS + ['run'], run_rows),
            ('Requests', REQUEST_COLUMNS, requests), ('Warmup', REQUEST_COLUMNS, warmup),
            ('Errors', ['point', 'phase', 'run', 'request_index', 'http_status', 'error', 'validation_errors'], errors),
            ('Config', ['key', 'value'], config),
        ])
        dump_json(self.directory / 'manifest.json', self.manifest)
