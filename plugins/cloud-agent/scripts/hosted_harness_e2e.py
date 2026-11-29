#!/usr/bin/env python3
"""Real hosted-run acceptance; no mocks, DB writes or resource deletion.

Run only after integration is installed. Credentials and exported native history
stay in private files. The normal visit prepares once; idle/status/event reads
never explicitly wake. The test sends one new task and retries its same key.
"""
import argparse
import asyncio
import hashlib
import json
import secrets
import time
import traceback
from pathlib import Path
from playwright.async_api import async_playwright, expect


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--portal-url', default='http://127.0.0.1:28842')
    parser.add_argument('--skip-idle', action='store_true', help='warm submission smoke only; do not claim cold acceptance')
    args = parser.parse_args()
    credentials = json.loads(args.credentials.read_text())['portal']
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    started = time.monotonic()
    nonce = secrets.token_hex(8)
    input_file = 'hosted-input-' + nonce + '.json'
    result_file = 'hosted-result-' + nonce + '.txt'
    a, b = secrets.randbelow(1000), secrets.randbelow(1000)
    expected = 'HOSTED_VERIFIED:' + nonce + ':' + str(a + b)
    evidence = {'started_at': time.time(), 'checks': [], 'nonce': nonce}

    def check(name, **facts):
        evidence['checks'].append({'name': name, 'timestamp': time.time(), 'elapsed_seconds': round(time.monotonic() - started, 3), **facts})
        (args.output / 'evidence.json').write_text(json.dumps(evidence, indent=2))

    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(accept_downloads=True, viewport={'width': 1440, 'height': 1000}, locale='zh-CN')
        page = await context.new_page()
        await page.add_init_script("""
            window.__hostedHistoryVisible = null;
            new MutationObserver(() => {
                const element=document.getElementById('messages');
                if(window.__hostedHistoryVisible===null && element && element.children.length)
                    window.__hostedHistoryVisible=performance.now();
            }).observe(document,{childList:true,subtree:true});
        """)
        network = []
        def record_request(request):
            if '/events' in request.url:
                network.append({'url': request.url, 'method': request.method})
        page.on('request', record_request)
        async def public(path, method='GET', body=None, headers=None):
            return await page.evaluate("""async q => {
                const response=await fetch('/api/v1'+q.path,{method:q.method,headers:{...(q.body?{'Content-Type':'application/json'}:{}),...q.headers},body:q.body?JSON.stringify(q.body):undefined});
                return {status:response.status,body:await response.json()};
            }""", {'path': path, 'method': method, 'body': body, 'headers': headers or {}})
        async def all_events(workspace, cursor):
            items = []
            for _ in range(100):
                result = await public('/workspaces/' + workspace + '/events?after=' + cursor + '&limit=200')
                if result['status'] != 200:
                    raise AssertionError('persisted event query failed')
                batch = result['body']
                items.extend(batch['events'])
                cursor = batch['cursor']
                if not batch['has_more']:
                    return items, cursor
            raise AssertionError('event pagination exceeded bounded test budget')
        try:
            await page.goto(args.portal_url)
            await page.locator('#email').fill(credentials['email'])
            await page.locator('#password').fill(credentials['password'])
            await page.locator('#login').click()
            await expect(page.locator('#app')).to_be_visible(timeout=30000)
            await expect(page.locator('#state')).to_contain_text('沙箱', timeout=30000)
            workspaces = await public('/workspaces')
            if workspaces['status'] != 200 or not workspaces['body']:
                raise AssertionError('no durable workspace')
            workspace = workspaces['body'][0]['id']
            old = await public('/workspaces/' + workspace)
            old_messages = [item for item in old['body']['messages'] if item.get('content')]
            if not old_messages:
                raise AssertionError('this history-resume acceptance requires the existing demo history')
            await expect(page.locator('#messages')).to_contain_text(old_messages[-1]['content'][:80])
            check('persistent_history_visible_before_task', workspace_id=workspace, old_message_count=len(old_messages))
            # This explicit user upload may wait for the visit preparation. The
            # following idle interval separates it from cold run admission.
            await page.locator('#upload').set_input_files({'name': input_file, 'mimeType': 'application/json', 'buffer': json.dumps({'nonce': nonce, 'a': a, 'b': b}).encode()})
            await expect(page.locator('#files')).to_contain_text(input_file, timeout=180000)
            await expect(page.locator('#files a').filter(has_text=result_file)).to_have_count(0)
            await page.wait_for_function("() => performance.getEntriesByType('resource').some(item=>item.name.endsWith('/wake'))", timeout=15000)
            visit = await page.evaluate("""() => ({history_visible:window.__hostedHistoryVisible,wake_started:performance.getEntriesByType('resource').filter(item=>item.name.endsWith('/wake'))[0].startTime})""")
            if visit['history_visible'] is None or visit['history_visible'] > visit['wake_started']:
                raise AssertionError('old history waited for background wake')
            check('old_history_rendered_before_background_wake', **visit)
            before_events, cursor = await all_events(workspace, '')
            check('unique_input_uploaded_result_absent', input_file=input_file, result_file=result_file)
            if not args.skip_idle:
                check('cold_admission_idle_observation_started')
                await expect(page.locator('#state')).to_contain_text('已保存并释放计算资源', timeout=300000)
                detail = await public('/workspaces/' + workspace + '?view=status')
                if detail['status'] != 200 or detail['body']['lease']['state'] != 'stopped':
                    raise AssertionError('cold admission did not begin from stopped lease')
                check('cold_admission_stopped_confirmed')
            prompt = 'Read /workspace/' + input_file + ' using the read tool. Parse the JSON a, b and nonce. Compute a+b and write /workspace/' + result_file + ' with exactly HOSTED_VERIFIED:<nonce>:<sum>, replacing placeholders with the file nonce and integer sum. Read the saved file back and confirm it.'
            await expect(page.locator('#submit')).to_be_enabled(timeout=15000)
            await page.locator('#prompt').fill(prompt)
            admission_started = time.monotonic()
            async with page.expect_response(lambda response: response.url.endswith('/runs') and response.request.method == 'POST', timeout=15000) as submitted:
                await page.locator('#submit').click()
            response = await submitted.value
            accepted = await response.json()
            latency = time.monotonic() - admission_started
            if response.status != 202 or accepted['task']['state'] != 'queued':
                raise AssertionError('run was not durably accepted with 202 queued')
            if latency > 5:
                raise AssertionError('admission waited for preparation or inference')
            task = accepted['task']['id']
            key = response.request.headers.get('idempotency-key')
            if not key:
                raise AssertionError('UI did not send an idempotency key')
            check('durable_202_before_execution', task_id=task, seconds=round(latency, 3), cold=not args.skip_idle)
            retry = await public('/workspaces/' + workspace + '/runs', 'POST', {'message': prompt}, {'Idempotency-Key': key})
            if retry['status'] != 202 or retry['body']['task']['id'] != task or retry['body']['created']:
                raise AssertionError('same key retry duplicated durable task')
            conflict = await public('/workspaces/' + workspace + '/runs', 'POST', {'message': prompt + ' changed'}, {'Idempotency-Key': key})
            if conflict['status'] != 409:
                raise AssertionError('same key with changed input did not conflict')
            check('same_key_retry_and_changed_input_conflict')
            subscriptions_before = len(network)
            await page.reload()
            await expect(page.locator('#app')).to_be_visible()
            await page.wait_for_function("""id => {
                const node=document.querySelector('[data-task-id="'+id+'"]');
                return Boolean(node && /^(completed|failed|unknown)/.test(node.textContent));
            }""", arg=task, timeout=600000)
            result = await public('/workspaces/' + workspace)
            persisted = next(item for item in result['body']['tasks'] if item['id'] == task)
            if persisted['state'] != 'completed':
                check('actual_task_failure', state=persisted['state'], reason=persisted.get('error', ''))
                raise AssertionError('actual hosted task did not complete')
            if len(network) <= subscriptions_before:
                raise AssertionError('refresh did not reconnect the persisted event subscription')
            check('task_completed_after_browser_reload')
            await expect(page.locator('#artifacts')).to_contain_text(result_file, timeout=30000)
            async with page.expect_download() as artifact:
                await page.locator('#artifacts a').filter(has_text=result_file).first.click()
            artifact_path = args.output / result_file
            await (await artifact.value).save_as(str(artifact_path))
            if artifact_path.read_text().strip() != expected:
                raise AssertionError('agent-produced file did not match undisclosed input calculation')
            events, _ = await all_events(workspace, cursor)
            own = [event for event in events if event['task_id'] == task]
            counts = {kind: sum(event['type'] == kind for event in own) for kind in ['run.accepted', 'run.started', 'run.completed']}
            bindings = {event['data']['run_id'] for event in own if event['type'] == 'agent.run.bound'}
            if any(value != 1 for value in counts.values()) or len(bindings) != 1:
                raise AssertionError('idempotent task did not have one dispatch and native run binding')
            async with page.expect_download(timeout=90000) as native:
                # Native CLI/RPC has a 75s bounded command window; do not apply
                # Playwright's unrelated 30s navigation-action default.
                await page.locator('#agent-export').click(timeout=90000)
            history_path = args.output / 'native-history.json'
            await (await native.value).save_as(str(history_path))
            history_path.chmod(0o600)
            history = json.loads(history_path.read_text())
            messages = history.get('messages', [])
            user_prompts = sum(message.get('role') == 'user' and prompt in json.dumps(message.get('content', '')) for message in messages)
            if user_prompts != 1:
                raise AssertionError('native history did not show exactly one submitted user prompt')
            calls = [content for message in messages for content in (message.get('content') if isinstance(message.get('content'), list) else []) if isinstance(content, dict) and content.get('type') == 'toolCall']
            reads = {call['id'] for call in calls if call.get('name') == 'read' and input_file in json.dumps(call.get('arguments', {}))}
            results = [message for message in messages if message.get('role') == 'toolResult' and message.get('toolCallId') in reads and not message.get('isError')]
            if not reads or not results:
                raise AssertionError('native history did not prove the undisclosed input was read')
            last = [message for message in messages if message.get('role') == 'assistant'][-1]
            usage = {key: value for key, value in (last.get('usage') or {}).items() if isinstance(value, (int, float))}
            if not any(value > 0 for value in usage.values()):
                raise AssertionError('native assistant did not report actual usage')
            check('one_native_binding_actual_tool_and_artifact', run_ids=list(bindings), counts=counts, native_user_prompts=user_prompts, provider=last.get('provider'), model=last.get('model'), usage=usage, sha256=hashlib.sha256(artifact_path.read_bytes()).hexdigest())
            evidence['event_requests'] = network
            await page.screenshot(path=str(args.output / 'hosted-run-completed.png'), full_page=True)
            await page.locator('#logout').click()
            await expect(page.locator('#auth')).to_be_visible()
            if (await public('/me'))['status'] != 401:
                raise AssertionError('logout did not revoke the session')
            check('logout_revoked')
        except Exception as error:
            check('failure', failure_type=type(error).__name__, frames=[{'file': Path(frame.filename).name, 'line': frame.lineno} for frame in traceback.extract_tb(error.__traceback__)])
            await page.screenshot(path=str(args.output / 'failure.png'), full_page=True)
            raise
        finally:
            await context.close()
            await browser.close()


if __name__ == '__main__':
    try:
        asyncio.run(main())
    except Exception as error:
        print(json.dumps({'failure_type': type(error).__name__, 'details': 'inspect private evidence directory'}))
        raise SystemExit(1)
