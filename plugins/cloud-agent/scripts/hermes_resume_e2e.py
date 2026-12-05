#!/usr/bin/env python3
"""Two real Hermes idle/resume turns after attachments_ux_e2e completes.

Run only on the remote test host after root deploys. No mocks, DB writes,
resource cleanup, model changes, or explicit sandbox-control calls. Existing
round task IDs are observed, never submitted again. Lost admission responses
can retry the same persisted key. This does not claim exactly-once native tools.
Native exports are private; a late export which itself restores a paused runtime
is recorded separately from the history-only, no-wake browser measurements.
"""
import argparse
import asyncio
import fcntl
import hashlib
import json
import re
import secrets
import time
import traceback
from pathlib import Path
from urllib.parse import urlsplit
from playwright.async_api import async_playwright, expect, TimeoutError as PlaywrightTimeoutError


MAX_NATIVE_BYTES = 8 << 20


def save_json(path, value):
    temporary = path.with_suffix('.tmp')
    temporary.write_text(json.dumps(value, ensure_ascii=False, indent=2))
    temporary.chmod(0o600)
    temporary.replace(path)


def text_of(value):
    if isinstance(value, str):
        return value
    if isinstance(value, list):
        return '\n'.join(text_of(item) for item in value)
    if isinstance(value, dict):
        return '\n'.join(text_of(item) for item in value.values())
    return ''


def native_messages(history):
    if isinstance(history, list):
        messages = history
    elif isinstance(history, dict):
        messages = history.get('messages')
        if messages is None and isinstance(history.get('data'), list):
            messages = history['data']
        if messages is None and isinstance(history.get('data'), dict):
            messages = history['data'].get('messages')
    else:
        messages = None
    if not isinstance(messages, list) or any(not isinstance(item, dict) for item in messages):
        raise AssertionError('native transcript has no recognized message list')
    return messages


def native_read_proof(history, marker, original_prompt, result_file, expected):
    messages = native_messages(history)
    original_present = any(item.get('role') == 'user' and original_prompt in text_of(item.get('content')) for item in messages)
    indices = [index for index, item in enumerate(messages) if item.get('role') == 'user' and marker in text_of(item.get('content'))]
    if not original_present or not indices:
        raise AssertionError('native session lost the original user turn or the new recovery turn')
    fresh = messages[indices[-1] + 1:]
    calls = []
    for message in fresh:
        raw = message.get('tool_calls') or []
        if isinstance(raw, str):
            raw = json.loads(raw)
        if not isinstance(raw, list):
            raise AssertionError('native tool call list is malformed')
        for call in raw:
            if not isinstance(call, dict):
                raise AssertionError('native tool call entry is malformed')
            function = call.get('function') or {}
            calls.append({'id': call.get('id'), 'name': function.get('name'), 'arguments': function.get('arguments', '')})
        if isinstance(message.get('content'), list):
            for content in message['content']:
                if isinstance(content, dict) and content.get('type') == 'toolCall':
                    calls.append({'id': content.get('id'), 'name': content.get('name'), 'arguments': content.get('arguments', {})})
    candidates = {}
    for call in calls:
        raw_arguments = call['arguments']
        if isinstance(raw_arguments, str):
            try:
                raw_arguments = json.loads(raw_arguments)
            except ValueError:
                pass
        name, arguments = call['name'], text_of(raw_arguments)
        if name in ('read_file', 'read') and result_file in arguments:
            candidates[call['id']] = name
        elif name == 'terminal' and result_file in arguments and re.search(r'\b(cat|head|tail|sed|awk|python3?|base64|xxd)\b|read_text|read_bytes', arguments):
            candidates[call['id']] = name
    matches = []
    for message in fresh:
        call_id = message.get('tool_call_id') or message.get('toolCallId')
        if message.get('role') in ('tool', 'toolResult') and call_id in candidates and not message.get('isError') and expected in text_of(message.get('content')):
            matches.append(candidates[call_id])
    if not matches:
        raise AssertionError('new native turn has no matched read/terminal result containing the original file content')
    assistants = [item for item in fresh if item.get('role') == 'assistant']
    reported_models = sorted({item.get('model') for item in assistants if isinstance(item.get('model'), str)})
    # Never export arguments, tool output, environment or arbitrary metadata in
    # the summary. The complete transcript stays in the private raw file.
    return {'original_turn_retained': True, 'marker_user_turns': len(indices), 'matched_tool_results': len(matches), 'tools': sorted(set(matches)), 'reported_models': reported_models}


def binding_of(workspace):
    model = workspace['model']
    return {'workspace_id': workspace['id'], 'agent_kind': workspace.get('agent_kind'), 'storage_kind': workspace.get('storage_kind'), 'deployment_id': workspace['deployment_id'], 'instance_epoch': model.get('instance_epoch'), 'model': model.get('model'), 'source': model.get('source'), 'revision': model.get('revision'), 'quantization': model.get('quantization'), 'storage_dtype': model.get('storage_dtype'), 'compute_dtype': model.get('compute_dtype'), 'model_snapshot': model}


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--state', type=Path, required=True, help='completed attachments_ux_e2e attachment-state.json')
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--resume-state', type=Path)
    parser.add_argument('--expect-storage', choices=['cube-rootfs-pause-v1', 'cube-pvc-v1'], default='cube-rootfs-pause-v1')
    parser.add_argument('--portal-url', default='http://127.0.0.1:28842')
    parser.add_argument('--idle-timeout', type=int, default=300)
    parser.add_argument('--task-timeout', type=int, default=600)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    args.output.chmod(0o700)
    progress_path = args.resume_state or args.output / 'hermes-resume-state.json'
    lock_path = progress_path.with_suffix('.lock')
    lock = lock_path.open('a')
    lock_path.chmod(0o600)
    fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    source = json.loads(args.state.read_text())
    for required in ('workspace_id', 'task_id', 'expected', 'result_file', 'prompt'):
        if not source.get(required):
            raise AssertionError('source upload/run state is incomplete: ' + required)
    workspace = source['workspace_id']
    progress = json.loads(progress_path.read_text()) if progress_path.exists() else {'source_state': str(args.state.resolve()), 'workspace_id': workspace, 'original_task_id': source['task_id'], 'rounds': [], 'checks': []}
    if progress['workspace_id'] != workspace or progress['original_task_id'] != source['task_id'] or len(progress['rounds']) > 2:
        raise AssertionError('resume state belongs to a different task or workspace')
    attempt_started = time.monotonic()

    def check(name, **facts):
        progress['checks'].append({'name': name, 'timestamp': time.time(), 'attempt_elapsed_seconds': round(time.monotonic() - attempt_started, 3), **facts})
        save_json(progress_path, progress)

    credentials = json.loads(args.credentials.read_text())['portal']
    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(accept_downloads=True, viewport={'width': 1440, 'height': 1000}, locale='zh-CN')
        page = await context.new_page()
        requests = []
        page.on('request', lambda request: requests.append({'path': urlsplit(request.url).path, 'method': request.method}))

        async def api(path, method='GET', body=None, headers=None):
            value = await page.evaluate("""async input=>{const response=await fetch('/api/v1'+input.path,{method:input.method,headers:{...(input.body?{'Content-Type':'application/json'}:{}),...input.headers},body:input.body?JSON.stringify(input.body):undefined});return {status:response.status,body:await response.json()};}""", {'path': path, 'method': method, 'body': body, 'headers': headers or {}})
            if value['status'] != 200:
                raise AssertionError('public read failed: ' + path.split('?')[0] + ' status ' + str(value['status']))
            return value['body']

        async def detail(status=False):
            value = await api('/workspaces/' + workspace + ('?view=status' if status else ''))
            actual = binding_of(value['workspace'])
            if progress.get('binding') and actual != progress['binding']:
                raise AssertionError('workspace Agent, immutable model snapshot or epoch changed')
            return value

        async def choose_workspace():
            await expect(page.locator('#app')).to_be_visible(timeout=30000)
            await page.get_by_role('button', name=workspace[:8], exact=True).click()
            await expect(page.locator('#agent-kind')).to_have_text('当前工作空间：Hermes Agent', timeout=30000)

        async def wait_stopped(label):
            deadline = time.monotonic() + args.idle_timeout
            while time.monotonic() < deadline:
                value = await detail(True)
                if value['lease']['state'] == 'stopped':
                    evidence = {'state': 'stopped', 'sandbox_id': value['lease'].get('sandbox_id'), 'observed_at': time.time()}
                    check(label, **evidence)
                    return evidence
                try:
                    await page.wait_for_event('response', predicate=lambda response: urlsplit(response.url).path == '/api/v1/workspaces/' + workspace and response.request.method == 'GET' and response.status == 200, timeout=min(35000, max(1, (deadline - time.monotonic()) * 1000)))
                except PlaywrightTimeoutError:
                    continue
            raise AssertionError('workspace did not reach publicly confirmed stopped state')

        async def events(after=''):
            collected = []
            for _ in range(100):
                result = await api('/workspaces/' + workspace + '/events?after=' + after + '&limit=200')
                collected.extend(result['events'])
                after = result['cursor']  # Opaque, never parsed or incremented.
                if not result['has_more']:
                    return collected, after
            raise AssertionError('event replay exceeded the bounded page budget')

        async def wait_task(task_id):
            await page.wait_for_function("id=>{const node=document.querySelector('[data-task-id=\"'+id+'\"]');return Boolean(node&&['completed','failed','unknown'].includes(node.dataset.state));}", arg=task_id, timeout=args.task_timeout * 1000)
            value = await detail()
            task = next((item for item in value['tasks'] if item['id'] == task_id), None)
            if task is None or task['state'] != 'completed':
                check('existing_task_unresolved_no_resubmission', task_id=task_id, state=task['state'] if task else 'not-visible')
                raise AssertionError('task has not completed; its saved ID must be observed, not resubmitted')
            return value

        def no_runtime_calls(start):
            return not any(item['path'].endswith(('/wake', '/files', '/file', '/agent-history', '/runs')) for item in requests[start:])

        try:
            await page.goto(args.portal_url)
            await page.locator('#email').fill(credentials['email'])
            await page.locator('#password').fill(credentials['password'])
            await page.locator('#login').click()
            await choose_workspace()
            initial = await detail()
            original = next((item for item in initial['tasks'] if item['id'] == source['task_id']), None)
            if original is None or original['state'] != 'completed':
                raise AssertionError('the original attachment task must already be completed')
            binding = binding_of(initial['workspace'])
            if binding['storage_kind'] != args.expect_storage or binding['agent_kind'] != 'hermes' or not binding['instance_epoch'] or 'qwen3-8b' not in binding['model'].lower() or binding['quantization'] != 'none':
                raise AssertionError('the fixed original Qwen3-8B/Hermes model binding is not present')
            if source.get('binding') and (source['binding']['workspace_id'] != workspace or source['binding']['agent_kind'] != binding['agent_kind'] or source['binding'].get('storage_kind') != binding['storage_kind'] or source['binding']['deployment_id'] != binding['deployment_id'] or source['binding']['model_snapshot'] != binding['model_snapshot']):
                raise AssertionError('original upload/run model receipt no longer matches the resumed workspace')
            progress.setdefault('binding', binding)
            progress.setdefault('history_reference', next((item['content'][:120] for item in reversed(initial['messages']) if item.get('content')), source['prompt'][:120]))
            save_json(progress_path, progress)
            check('original_completed_binding_confirmed', **binding)

            for index in range(2):
                number = index + 1
                if index == len(progress['rounds']):
                    progress['rounds'].append({'number': number})
                    save_json(progress_path, progress)
                round_state = progress['rounds'][index]
                if round_state.get('native_verified') and round_state.get('idle_after'):
                    check('round_already_verified_no_dispatch', round=number, task_id=round_state['task_id'])
                    continue
                if not round_state.get('task_id'):
                    round_state['idle_before'] = await wait_stopped('round_' + str(number) + '_idle_before')
                    start_requests = len(requests)
                    opened = time.monotonic()
                    await page.reload(wait_until='domcontentloaded')
                    await choose_workspace()
                    await expect(page.locator('#messages')).to_contain_text(progress['history_reference'])
                    visible_seconds = time.monotonic() - opened
                    after_open = await detail(True)
                    if not no_runtime_calls(start_requests) or after_open['lease']['state'] != 'stopped':
                        raise AssertionError('opening portal history woke the paused workspace')
                    check('history_visible_without_wake', round=number, seconds=round(visible_seconds, 3))
                    await page.screenshot(path=str(args.output / ('round-' + str(number) + '-history-paused.png')), full_page=True)
                    if not round_state.get('key'):
                        marker = '会话核对编号-' + secrets.token_hex(8)
                        prompt = '请延续本会话，使用文件或终端工具重新读取之前任务已经生成并核验过的那份成果文件。不要重新生成或修改文件，回复它的完整内容。' + marker
                        if source['expected'] in prompt or source['result_file'] in prompt or source.get('nonce', '\x00') in prompt or '/' in prompt or '\\' in prompt:
                            raise AssertionError('recovery prompt leaked the original answer or file path')
                        _, cursor = await events()
                        round_state.update({'key': secrets.token_hex(16), 'marker': marker, 'prompt': prompt, 'event_cursor_before': cursor})
                        save_json(progress_path, progress)
                    me = await api('/me')
                    await expect(page.locator('#attachment-chips [data-upload-id]')).to_have_count(0)
                    await page.locator('#prompt').fill(round_state['prompt'])
                    await page.evaluate("input=>sessionStorage.setItem('cloud-agent-pending:'+input.owner+':'+input.workspace,JSON.stringify({key:input.key,message:input.prompt,attachment_ids:[]}))", {'owner': me['id'], 'workspace': workspace, 'key': round_state['key'], 'prompt': round_state['prompt']})
                    round_state.setdefault('first_submit_attempt_at', time.time())
                    save_json(progress_path, progress)
                    async with page.expect_response(lambda response: response.url.endswith('/runs') and response.request.method == 'POST', timeout=15000) as submitted:
                        await page.locator('#submit').click()
                    response = await submitted.value
                    accepted = await response.json()
                    if response.request.headers.get('idempotency-key') != round_state['key'] or response.status != 202 or response.request.post_data_json != {'message': round_state['prompt'], 'attachment_ids': []}:
                        raise AssertionError('recovery task admission did not retain the private, attachment-free prompt')
                    round_state['task_id'] = accepted['task']['id']
                    save_json(progress_path, progress)
                    check('round_durable_task_accepted', round=number, task_id=round_state['task_id'])
                # A saved task ID always bypasses the submission branch above.
                value = await wait_task(round_state['task_id'])
                all_events, _ = await events()
                own = [event for event in all_events if event['task_id'] == round_state['task_id']]
                lifecycle = {}
                for kind in ('run.accepted', 'run.started', 'run.completed'):
                    matches = [event for event in own if event['type'] == kind]
                    if len(matches) != 1:
                        raise AssertionError('round does not have one durable acceptance/dispatch/completion')
                    lifecycle[kind] = matches[0]
                accepted_at, started_at, completed_at = [lifecycle[kind]['created_at'] for kind in ('run.accepted', 'run.started', 'run.completed')]
                if not accepted_at <= started_at <= completed_at:
                    raise AssertionError('event clocks do not support a valid duration measurement')
                message_id = lifecycle['run.completed']['data'].get('message_id')
                answer = next((item['content'] for item in value['messages'] if str(item['id']) == str(message_id) and item['role'] == 'assistant'), None)
                if not answer or source['expected'] not in answer:
                    raise AssertionError('the exact completed task reply did not contain the original undisclosed result')
                bound = {event['data']['run_id'] for event in own if event['type'] == 'agent.run.bound' and event['data'].get('driver') == 'hermes'}
                if len(bound) != 1:
                    raise AssertionError('round did not retain one Hermes-native run identity')
                round_state['timings'] = {'timestamp_unit': 'unix_seconds', 'accepted_at': accepted_at, 'started_at': started_at, 'completed_at': completed_at, 'accepted_to_started_seconds': started_at - accepted_at, 'started_to_completed_seconds': completed_at - started_at, 'accepted_to_completed_seconds': completed_at - accepted_at}
                before_export = await detail(True)
                native = await context.request.get(args.portal_url.rstrip('/') + '/api/v1/workspaces/' + workspace + '/agent-history', timeout=90000)
                if native.status != 200:
                    raise AssertionError('native Hermes transcript could not be exported')
                raw = await native.body()
                if len(raw) > MAX_NATIVE_BYTES:
                    raise AssertionError('native history exceeded the bounded evidence limit')
                native_path = args.output / ('round-' + str(number) + '-native-history.json')
                native_path.write_bytes(raw)
                native_path.chmod(0o600)
                native_document = json.loads(raw)
                pagination = native_document.get('pagination', {}) if isinstance(native_document, dict) else {}
                if isinstance(native_document, dict) and native_document.get('complete') is not True and pagination.get('limit') and pagination.get('returned', 0) >= pagination['limit']:
                    raise AssertionError('native export reached its API page limit; full lineage proof needs pagination')
                proof = native_read_proof(native_document, round_state['marker'], source['prompt'], source['result_file'], source['expected'])
                round_state['native_verified'] = True
                round_state['native_path'] = str(native_path)
                round_state['native_sha256'] = hashlib.sha256(raw).hexdigest()
                round_state['native_proof'] = proof
                round_state['native_export_observer_wake'] = before_export['lease']['state'] == 'stopped'
                round_state['native_run_ids'] = sorted(bound)
                save_json(progress_path, progress)
                check('round_native_session_and_read_verified', round=number, task_id=round_state['task_id'], native_run_ids=sorted(bound), native_export_observer_wake=round_state['native_export_observer_wake'], timings=round_state['timings'], **proof)
                await page.screenshot(path=str(args.output / ('round-' + str(number) + '-completed.png')), full_page=True)
                round_state['idle_after'] = await wait_stopped('round_' + str(number) + '_idle_released_after')
                save_json(progress_path, progress)
                await page.screenshot(path=str(args.output / ('round-' + str(number) + '-idle-released.png')), full_page=True)
            progress['verified_two_rounds'] = all(item.get('native_verified') and item.get('idle_after', {}).get('state') == 'stopped' for item in progress['rounds']) and len(progress['rounds']) == 2
            save_json(progress_path, progress)
            check('two_rounds_complete', verified=progress['verified_two_rounds'])
        except Exception as error:
            check('failure', failure_type=type(error).__name__, frames=[{'file': Path(frame.filename).name, 'line': frame.lineno} for frame in traceback.extract_tb(error.__traceback__)])
            await page.screenshot(path=str(args.output / 'failure.png'), full_page=True)
            raise
        finally:
            await context.close()
            await browser.close()
            lock.close()


if __name__ == '__main__':
    try:
        asyncio.run(main())
    except Exception as error:
        print(json.dumps({'failure_type': type(error).__name__, 'details': 'inspect private evidence directory'}))
        raise SystemExit(1)
