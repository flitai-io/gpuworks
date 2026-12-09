#!/usr/bin/env python3
"""Real single-slot Hermes handoff acceptance; prepare remotely, do not auto-run.

Requires a completed A task state from attachments_ux_e2e.py. No cleanup, runtime
configuration, explicit pause/stop or active-task interruption. A late natural
idle is an inconclusive pressure test, never a successful handoff. A persisted
B task ID is only observed on restart; uncertain admissions reuse the saved key.
"""
import argparse
import asyncio
import fcntl
import json
import secrets
import time
import traceback
from pathlib import Path
from playwright.async_api import async_playwright, expect


class PressureNotProven(Exception):
    pass


def save(path, value):
    temporary = path.with_suffix('.tmp')
    temporary.write_text(json.dumps(value, ensure_ascii=False, indent=2))
    temporary.chmod(0o600)
    temporary.replace(path)


def binding(workspace):
    return {'agent_kind': workspace.get('agent_kind'), 'storage_kind': workspace.get('storage_kind'), 'deployment_id': workspace['deployment_id'], 'model': workspace['model']}


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--source-state', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--state', type=Path)
    parser.add_argument('--expect-storage', choices=['cube-rootfs-pause-v1', 'cube-pvc-v1'], default='cube-rootfs-pause-v1')
    parser.add_argument('--portal-url', default='http://127.0.0.1:28842')
    parser.add_argument('--idle-seconds', type=int, help='actual configured idle duration; never changed')
    parser.add_argument('--timeout', type=int, default=600)
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    args.output.chmod(0o700)
    path = args.state or args.output / 'capacity-state.json'
    lock_path = path.with_suffix('.lock')
    lock = lock_path.open('a')
    lock_path.chmod(0o600)
    fcntl.flock(lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
    credentials = json.loads(args.credentials.read_text())
    source = json.loads(args.source_state.read_text())
    a_id, a_task = source['workspace_id'], source['task_id']
    idle = args.idle_seconds or credentials.get('plugin_config', {}).get('idle_seconds')
    if not isinstance(idle, int) or idle <= 0:
        raise AssertionError('supply the actual configured idle duration; no guessed pressure deadline')
    state = json.loads(path.read_text()) if path.exists() else {'a_workspace_id': a_id, 'a_task_id': a_task, 'checks': []}
    if state['a_workspace_id'] != a_id or state['a_task_id'] != a_task:
        raise AssertionError('capacity state belongs to another source task')
    began = time.monotonic()

    def check(name, **facts):
        state['checks'].append({'name': name, 'timestamp': time.time(), 'elapsed_seconds': round(time.monotonic() - began, 3), **facts})
        save(path, state)

    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(viewport={'width': 1440, 'height': 1000}, locale='zh-CN')
        page = await context.new_page()

        async def api(endpoint, method='GET', body=None):
            result = await page.evaluate("""async v=>{const r=await fetch('/api/v1'+v.path,{method:v.method,headers:{'Content-Type':'application/json'},body:v.body?JSON.stringify(v.body):undefined});return {status:r.status,body:await r.json()}}""", {'path': endpoint, 'method': method, 'body': body})
            if result['status'] not in (200, 201):
                raise AssertionError('public API status ' + str(result['status']) + ': ' + endpoint)
            return result['body']

        async def detail(workspace, status=False):
            value = await api('/workspaces/' + workspace + ('?view=status' if status else ''))
            if state.get('binding') and binding(value['workspace']) != state['binding']:
                raise AssertionError('workspace does not retain the exact Hermes/model snapshot')
            return value

        try:
            await page.goto(args.portal_url)
            await page.locator('#email').fill(credentials['portal']['email'])
            await page.locator('#password').fill(credentials['portal']['password'])
            await page.locator('#login').click()
            await expect(page.locator('#app')).to_be_visible(timeout=30000)
            a = await detail(a_id)
            task = next((item for item in a['tasks'] if item['id'] == a_task), None)
            if not task or task['state'] != 'completed' or any(item['state'] in ('queued', 'running', 'unknown') for item in a['tasks']):
                raise AssertionError('A must have its completed source task and no unresolved work')
            identity = binding(a['workspace'])
            model = identity['model']
            if identity['storage_kind'] != args.expect_storage or identity['agent_kind'] != 'hermes' or 'qwen3-8b' not in model.get('model', '').lower() or model.get('quantization') != 'none' or not model.get('instance_epoch'):
                raise AssertionError('fixed original Qwen3-8B/Hermes receipt missing')
            state.setdefault('binding', identity)
            if source.get('binding') and (source['binding']['model_snapshot'] != model or source['binding'].get('storage_kind') != identity['storage_kind']):
                raise AssertionError('source task model receipt has changed')
            # Save creation intent before POST. If its response was lost, only
            # adopt a unique matching new metadata record; never blindly create.
            if not state.get('b_workspace_id'):
                catalog = await api('/workspaces')
                if state.get('creation_intent'):
                    candidates = [item for item in catalog if item['id'] not in state['creation_intent']['known_ids'] and binding(item) == identity and item.get('user_id') == state['creation_intent']['owner_id'] and item.get('created_at', 0) >= int(state['creation_intent']['timestamp'])]
                    if len(candidates) != 1:
                        raise AssertionError('uncertain B metadata creation; resolve the saved intent without another POST')
                    state['b_workspace_id'] = candidates[0]['id']
                else:
                    state['creation_intent'] = {'known_ids': [item['id'] for item in catalog], 'owner_id': a['workspace']['user_id'], 'timestamp': time.time()}
                    save(path, state)
                    b = await api('/workspaces', 'POST', {'deployment_id': identity['deployment_id']})
                    state['b_workspace_id'] = b['id']
                save(path, state)
            b_id = state['b_workspace_id']
            if b_id == a_id:
                raise AssertionError('capacity requires two distinct workspaces')
            await detail(b_id)
            # A is restored only before a new admission. Restarting with an
            # existing B task ID never wakes A or starts another capacity trial.
            if not state.get('task_id'):
                if not state.get('key'):
                    state.update({'key': secrets.token_hex(16), 'expected': 'CAPACITY_OK_' + secrets.token_hex(8)})
                    state['prompt'] = '请直接回复以下标记，不需要工具：' + state['expected']
                    save(path, state)
                if not state.get('wake_started_at'):
                    state['wake_started_at'] = time.time()
                    save(path, state)
                    await api('/workspaces/' + a_id + '/wake', 'POST', {})
                    active = await detail(a_id, True)
                    if active['lease']['state'] != 'running':
                        raise AssertionError('A did not become running after its public wake')
                    last_active = active['lease']['last_active']
                    if last_active < int(state['wake_started_at']) or last_active > time.time() + 1:
                        raise AssertionError('A last_active does not belong to this wake window')
                    state['pressure_deadline'] = last_active + idle
                    state['a_running_observed_at'] = time.time()
                    save(path, state)
                if not state.get('pressure_deadline'):
                    raise AssertionError('A wake outcome is uncertain; inspect the saved attempt without repeating it')
                await page.reload()
                await expect(page.locator('#app')).to_be_visible(timeout=30000)
                await page.get_by_role('button', name=b_id[:8], exact=True).click()
                await expect(page.locator('#agent-kind')).to_have_text('当前工作空间：Hermes Agent')
                await expect(page.locator('#attachment-chips [data-upload-id]')).to_have_count(0)
                await page.locator('#prompt').fill(state['prompt'])
                me = await api('/me')
                await page.evaluate("v=>sessionStorage.setItem('cloud-agent-pending:'+v.owner+':'+v.workspace,JSON.stringify({key:v.key,message:v.prompt,attachment_ids:[]}))", {'owner': me['id'], 'workspace': b_id, 'key': state['key'], 'prompt': state['prompt']})
                active = await detail(a_id, True)
                if active['lease']['state'] != 'running' or time.time() >= state['pressure_deadline']:
                    check('pressure_not_proven', reason='A no longer occupies the pre-idle window; no B submission')
                    state['result'] = 'pressure_not_proven'
                    save(path, state)
                    raise PressureNotProven()
                state.setdefault('submit_started_at', time.time())
                save(path, state)
                async with page.expect_response(lambda response: response.url.endswith('/runs') and response.request.method == 'POST', timeout=15000) as admitted:
                    await page.locator('#submit').click()
                response = await admitted.value
                accepted = await response.json()
                if response.status != 202 or response.request.headers.get('idempotency-key') != state['key']:
                    raise AssertionError('B was not admitted with the persisted key')
                state['task_id'] = accepted['task']['id']
                save(path, state)
                check('b_accepted_while_a_running', task_id=state['task_id'], pressure_deadline=state['pressure_deadline'])
            await page.get_by_role('button', name=b_id[:8], exact=True).click()
            deadline = time.monotonic() + args.timeout
            while time.monotonic() < deadline:
                a, b = await asyncio.gather(detail(a_id, True), detail(b_id, True))
                observed = time.time()
                task = next((item for item in b['tasks'] if item['id'] == state['task_id']), None)
                if a['lease']['state'] == 'stopped' and b['lease']['state'] == 'running' and task and task['state'] in ('running', 'completed') and observed < state['pressure_deadline'] and not state.get('handoff'):
                    state['handoff'] = {'observed_at': observed, 'a_state': 'stopped', 'b_state': b['lease']['state'], 'before_natural_idle_seconds': state['pressure_deadline'] - observed}
                    save(path, state)
                if any(item['state'] in ('queued', 'running', 'unknown') for item in a['tasks']):
                    raise AssertionError('A unexpectedly acquired unresolved work during the handoff')
                if task and task['state'] in ('failed', 'unknown', 'cancelled'):
                    check('b_terminal_failure', task_id=task['id'], state=task['state'])
                    raise AssertionError('B did not finish; do not retry its native work')
                if task and task['state'] == 'completed':
                    break
                await page.wait_for_timeout(250)
            else:
                raise AssertionError('B remains unresolved; retain its existing task ID')
            full = await detail(b_id)
            events, cursor = [], ''
            for _ in range(100):
                batch = await api('/workspaces/' + b_id + '/events?after=' + cursor + '&limit=200')
                events.extend(item for item in batch['events'] if item['task_id'] == state['task_id'])
                cursor = batch['cursor']
                if not batch['has_more']:
                    break
            else:
                raise AssertionError('bounded event replay exceeded')
            for kind in ('run.accepted', 'run.started', 'run.completed'):
                if sum(item['type'] == kind for item in events) != 1:
                    raise AssertionError('B did not retain exactly one durable admission/execution/terminal event')
            completed = next(item for item in events if item['type'] == 'run.completed')
            started = next(item for item in events if item['type'] == 'run.started')
            native_runs = {item['data']['run_id'] for item in events if item['type'] == 'agent.run.bound' and item['data'].get('driver') == 'hermes'}
            if len(native_runs) != 1:
                raise AssertionError('B does not have one Hermes-native run identity')
            if state.get('handoff') and started['created_at'] >= state['pressure_deadline']:
                raise AssertionError('B durable start contradicts the observed pre-idle handoff')
            answer = next((item['content'] for item in full['messages'] if str(item['id']) == str(completed['data'].get('message_id')) and item['role'] == 'assistant'), '')
            if state['expected'] not in answer:
                raise AssertionError('B exact task reply does not contain its random marker')
            notice = await page.locator('#notice').inner_text()
            if 'capacity' in notice.lower() or 'occupied' in notice.lower():
                raise AssertionError('raw capacity error was presented as the current portal notice')
            state['result'] = 'passed' if state.get('handoff') else 'pressure_not_proven'
            check('capacity_trial_finished', result=state['result'], task_id=state['task_id'], handoff=state.get('handoff'), admission_to_completion_seconds=completed['created_at'] - state['submit_started_at'])
            await page.screenshot(path=str(args.output / 'capacity-completed.png'), full_page=True)
            if state['result'] != 'passed':
                raise PressureNotProven()
        except PressureNotProven:
            await page.screenshot(path=str(args.output / 'capacity-inconclusive.png'), full_page=True)
            raise
        except Exception as error:
            check('failure', failure_type=type(error).__name__, frames=[{'file': Path(frame.filename).name, 'line': frame.lineno} for frame in traceback.extract_tb(error.__traceback__)])
            await page.screenshot(path=str(args.output / 'capacity-failure.png'), full_page=True)
            raise
        finally:
            await context.close()
            await browser.close()
            lock.close()


if __name__ == '__main__':
    try:
        asyncio.run(main())
    except PressureNotProven:
        print(json.dumps({'result': 'pressure_not_proven', 'details': 'no verified pre-idle handoff; inspect private state'}))
        raise SystemExit(2)
    except Exception as error:
        print(json.dumps({'failure_type': type(error).__name__, 'details': 'inspect private state and screenshots'}))
        raise SystemExit(1)
