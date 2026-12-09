#!/usr/bin/env python3
"""Real portal UX acceptance; run remotely after root deploys the package.

Upload phase never submits a model task. Run phase persists its idempotency key
before sending, so rerunning it observes/retries the same durable task instead
of submitting another one. Native side effects are not claimed exactly-once. No API mocks, DB writes, cleanup, or sandbox control calls.
"""
import argparse
import asyncio
import base64
import hashlib
import json
import secrets
import time
import traceback
from pathlib import Path
from urllib.parse import urlsplit
from playwright.async_api import async_playwright, expect


def digest(path):
    result = hashlib.sha256()
    with path.open('rb') as source:
        for chunk in iter(lambda: source.read(65536), b''):
            result.update(chunk)
    return result.hexdigest()


def save_json(path, value):
    temporary = path.with_suffix('.tmp')
    temporary.write_text(json.dumps(value, ensure_ascii=False, indent=2))
    temporary.chmod(0o600)
    temporary.replace(path)


def prepare_inputs(output):
    nonce = secrets.token_hex(8)
    a, b = secrets.randbelow(1000), secrets.randbelow(1000)
    first, second = output / 'input-a', output / 'input-b'
    first.mkdir(mode=0o700)
    second.mkdir(mode=0o700)
    paths = [first / '同名资料.txt', second / '同名资料.txt', output / '任务输入.json', output / ('原始数据-' + nonce + '.bin'), output / ('示例图片-' + nonce + '.png')]
    paths[0].write_text('第一份独立附件 ' + nonce)
    paths[1].write_text('第二份独立附件 ' + nonce)
    paths[2].write_text(json.dumps({'nonce': nonce, 'a': a, 'b': b}))
    with paths[3].open('wb') as binary:
        block = bytes(range(256)) * 256
        for _ in range(80):
            binary.write(block)  # Exactly 5 MiB, generated only on the test host.
    paths[4].write_bytes(base64.b64decode('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aZ1sAAAAASUVORK5CYII='))
    return {'nonce': nonce, 'expected': 'ATTACHMENT_VERIFIED:' + nonce + ':' + str(a + b), 'result_file': '附件成果-' + nonce + '.txt', 'files': [{'path': str(path), 'name': path.name, 'size': path.stat().st_size, 'sha256': digest(path)} for path in paths]}


def binding_of(workspace):
    model = workspace['model']
    return {'workspace_id': workspace['id'], 'agent_kind': workspace.get('agent_kind'), 'storage_kind': workspace.get('storage_kind'), 'deployment_id': workspace['deployment_id'], 'model_snapshot': model}


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    parser.add_argument('--state', type=Path)
    parser.add_argument('--phase', choices=['upload', 'run'], default='upload')
    parser.add_argument('--workspace-id')
    parser.add_argument('--create-workspace', action='store_true')
    parser.add_argument('--new-workspace', action='store_true', help='explicit isolated attempt; never replace a workspace already saved in state')
    parser.add_argument('--expect-agent', choices=['hermes', 'openclaw'], default='hermes')
    parser.add_argument('--expect-storage', choices=['cube-rootfs-pause-v1', 'cube-pvc-v1'], help='default: Hermes rootfs/Pause; OpenClaw legacy PVC')
    parser.add_argument('--portal-url', default='http://127.0.0.1:28842')
    args = parser.parse_args()
    if args.new_workspace and args.workspace_id:
        parser.error('--new-workspace cannot be combined with --workspace-id')
    expected_storage = args.expect_storage or ('cube-rootfs-pause-v1' if args.expect_agent == 'hermes' else 'cube-pvc-v1')
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    args.output.chmod(0o700)
    state_path = args.state or args.output / 'attachment-state.json'
    if args.phase == 'run' and not state_path.exists():
        raise ValueError('run phase requires the upload state file')
    state = json.loads(state_path.read_text()) if state_path.exists() else prepare_inputs(args.output)
    save_json(state_path, state)
    started = time.monotonic()
    evidence = {'phase': args.phase, 'started_at': time.time(), 'checks': []}
    credentials = json.loads(args.credentials.read_text())['portal']

    def check(name, **facts):
        evidence['checks'].append({'name': name, 'timestamp': time.time(), 'elapsed_seconds': round(time.monotonic() - started, 3), **facts})
        save_json(args.output / (args.phase + '-evidence.json'), evidence)

    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(accept_downloads=True, viewport={'width': 1440, 'height': 1000}, locale='zh-CN')
        page = await context.new_page()
        await page.add_init_script("""window.__uploadSeen=[];const previous=new Map();new MutationObserver(()=>{
          for(const element of document.querySelectorAll('[data-upload-id]')){
            const id=element.dataset.uploadId,state=element.dataset.state;
            if(previous.get(id)!==state){previous.set(id,state);window.__uploadSeen.push({id,state});if(window.__uploadSeen.length>256)window.__uploadSeen.shift();}
          }
        }).observe(document,{subtree:true,childList:true,attributes:true,attributeFilter:['data-state']});""")
        requests = []
        page.on('request', lambda request: requests.append({'path': urlsplit(request.url).path, 'method': request.method}))

        async def api(path, method='GET', body=None, headers=None):
            return await page.evaluate("""async input=>{const response=await fetch('/api/v1'+input.path,{method:input.method,headers:{...(input.body?{'Content-Type':'application/json'}:{}),...input.headers},body:input.body?JSON.stringify(input.body):undefined});return {status:response.status,body:await response.json()};}""", {'path': path, 'method': method, 'body': body, 'headers': headers or {}})

        try:
            await page.goto(args.portal_url)
            await page.locator('#email').fill(credentials['email'])
            await page.locator('#password').fill(credentials['password'])
            await page.locator('#login').click()
            await expect(page.locator('#app')).to_be_visible(timeout=30000)
            await expect(page.locator('#agent-kind')).not_to_contain_text('正在读取', timeout=30000)
            catalog = await api('/workspaces')
            workspace = state.get('workspace_id') or args.workspace_id
            if not workspace and state.get('creation_intent'):
                intent = state['creation_intent']
                candidates = [item for item in catalog['body'] if item['id'] not in intent['known_ids'] and item.get('user_id') == intent['owner_id'] and item.get('created_at', 0) >= int(intent['timestamp']) and item.get('agent_kind') == args.expect_agent and item.get('storage_kind') == expected_storage and item.get('deployment_id') == intent['deployment_id']]
                if len(candidates) != 1:
                    raise AssertionError('uncertain workspace creation; do not blindly submit another create request')
                workspace = candidates[0]['id']
                state['workspace_id'] = workspace
                save_json(state_path, state)
            if not workspace and not args.new_workspace:
                workspace = next((item['id'] for item in catalog['body'] if item.get('agent_kind') == args.expect_agent and item.get('storage_kind') == expected_storage), None)
            if not workspace and (args.create_workspace or args.new_workspace):
                await expect(page.locator('#models')).not_to_have_value('')
                me = (await api('/me'))['body']
                state['creation_intent'] = {'known_ids': [item['id'] for item in catalog['body']], 'owner_id': me['id'], 'timestamp': time.time(), 'deployment_id': await page.locator('#models').input_value()}
                save_json(state_path, state)
                async with page.expect_response(lambda response: response.url.endswith('/api/v1/workspaces') and response.request.method == 'POST') as created:
                    await page.locator('#create').click()
                creation_response = await created.value
                if creation_response.status not in (200, 201):
                    raise AssertionError('explicit workspace creation failed; retain the saved intent')
                workspace = (await creation_response.json())['id']
                state['workspace_id'] = workspace
                save_json(state_path, state)
            if not workspace:
                raise AssertionError('no matching agent workspace; provide --workspace-id or explicitly --create-workspace')
            await page.get_by_role('button', name=workspace[:8], exact=True).click()
            await expect(page.locator('#add-file')).to_be_enabled()
            detail = await api('/workspaces/' + workspace)
            if detail['body']['workspace'].get('agent_kind') != args.expect_agent:
                raise AssertionError('workspace agent identity did not match the backend facts')
            binding = binding_of(detail['body']['workspace'])
            if state.get('binding') and state['binding'] != binding:
                raise AssertionError('workspace Agent or immutable model snapshot changed between phases')
            state.setdefault('binding', binding)
            if binding['storage_kind'] != expected_storage:
                raise AssertionError('workspace storage does not match the expected immutable runtime contract')
            state['storage_kind'] = expected_storage
            model = binding['model_snapshot']
            if args.phase == 'run' and ('qwen3-8b' not in model.get('model', '').lower() or model.get('quantization') != 'none' or not model.get('instance_epoch') or model.get('deployment_id') != binding['deployment_id']):
                raise AssertionError('stop: acceptance must retain the original nonquantized Qwen3-8B binding')
            state['workspace_id'] = workspace
            state['agent_kind'] = args.expect_agent
            save_json(state_path, state)
            original_lease = detail['body']['lease']
            if any(request['path'].endswith('/wake') or request['path'].endswith('/files') for request in requests):
                raise AssertionError('history browsing eagerly touched the runtime')
            check('history_opened_without_wake', workspace_id=workspace, agent_kind=args.expect_agent, state=original_lease['state'])

            if args.phase == 'upload':
                if original_lease['state'] not in ['', 'stopped']:
                    await expect(page.locator('#state')).to_contain_text('已保存并释放计算资源', timeout=300000)
                    original_lease = (await api('/workspaces/' + workspace + '?view=status'))['body']['lease']
                existing = (await api('/workspaces/' + workspace + '/attachments'))['body']['items']
                for original in state['files']:
                    if not original.get('id'):
                        matches = [item for item in existing if item['name'] == original['name'] and item['sha256'] == original['sha256']]
                        if len(matches) > 1:
                            raise AssertionError('ambiguous persisted attachment recovery; do not upload another copy')
                        if len(matches) == 1:
                            original['id'] = matches[0]['id']
                pending = [item for item in state['files'] if not item.get('id')]
                save_json(state_path, state)
                await expect(page.locator('#add-file')).to_be_visible()
                await expect(page.locator('#add-image')).to_be_visible()
                if await page.locator('#upload-images').get_attribute('accept') != 'image/*':
                    raise AssertionError('image picker does not advertise image file selection')
                client = await context.new_cdp_session(page)
                await client.send('Network.enable')
                await client.send('Network.emulateNetworkConditions', {'offline': False, 'latency': 0, 'downloadThroughput': 10 * 1024 * 1024, 'uploadThroughput': 2 * 1024 * 1024})
                regular = [item['path'] for item in pending if not item['name'].endswith('.png')]
                if regular:
                    async with page.expect_file_chooser() as chooser:
                        await page.locator('#add-file').click()
                    await (await chooser.value).set_files(regular)
                images = [item['path'] for item in pending if item['name'].endswith('.png')]
                if images:
                    async with page.expect_file_chooser() as chooser:
                        await page.locator('#add-image').click()
                    await (await chooser.value).set_files(images)
                chips = page.locator('#attachment-chips [data-upload-id]')
                await expect(chips).to_have_count(len(pending))
                await expect(page.locator('#attachment-chips [data-state=ready]')).to_have_count(len(pending), timeout=180000)
                await client.send('Network.emulateNetworkConditions', {'offline': False, 'latency': 0, 'downloadThroughput': -1, 'uploadThroughput': -1})
                library = (await api('/workspaces/' + workspace + '/attachments'))['body']
                for original in state['files']:
                    matches = [item for item in library['items'] if item['name'] == original['name'] and item['sha256'] == original['sha256']]
                    if len(matches) != 1 or matches[0]['size'] != original['size']:
                        raise AssertionError('uploaded identity, size or hash mismatch')
                    original['id'] = matches[0]['id']
                    async with page.expect_download() as downloaded:
                        await page.locator('#attachment-library [data-attachment-id="' + original['id'] + '"] a').click()
                    target = args.output / ('download-' + original['id'] + '.bin')
                    await (await downloaded.value).save_as(str(target))
                    if digest(target) != original['sha256']:
                        raise AssertionError('download bytes differ from the selected original file')
                if state['files'][0]['id'] == state['files'][1]['id']:
                    raise AssertionError('same-name files were merged')
                current_lease = (await api('/workspaces/' + workspace + '?view=status'))['body']['lease']
                if (current_lease['state'], current_lease.get('sandbox_id')) != (original_lease['state'], original_lease.get('sandbox_id')):
                    raise AssertionError('upload or download changed sandbox lease state')
                if any(request['path'].endswith('/wake') or request['path'].endswith('/files') for request in requests):
                    raise AssertionError('attachment flow invoked the runtime')
                seen = await page.evaluate('window.__uploadSeen')
                if pending and not any(item['state'] in ['checking', 'queued', 'uploading', 'saving'] for item in seen):
                    raise AssertionError('no visible intermediate upload state was observed')
                for original in state['files']:
                    chip = page.locator('#attachment-chips [data-attachment-id="' + original['id'] + '"]')
                    if await chip.count() == 0:
                        await page.locator('#attachment-library [data-attachment-id="' + original['id'] + '"] button').click()
                save_json(state_path, state)
                check('file_and_image_buttons_raw_upload_ready_sha256', files=[{key: item[key] for key in ['id', 'name', 'size', 'sha256']} for item in state['files']], progress_states=seen, no_wake=True)
            else:
                if any(not item.get('id') for item in state['files']):
                    raise AssertionError('upload phase is incomplete; do not submit without every selected attachment')
                ids = [item['id'] for item in state['files']]
                if not state.get('task_id'):
                    if not state.get('submission_key'):
                        await expect(page.locator('#artifacts a').filter(has_text=state['result_file'])).to_have_count(0)
                    for attachment in ids:
                        chip = page.locator('#attachment-chips [data-attachment-id="' + attachment + '"]')
                        if await chip.count() == 0:
                            await page.locator('#attachment-library [data-attachment-id="' + attachment + '"] button').click()
                        await expect(chip).to_have_attribute('data-state', 'ready')
                    selected = await page.locator('#attachment-chips [data-attachment-id]').evaluate_all('(nodes)=>nodes.map(node=>node.dataset.attachmentId)')
                    if selected != ids:
                        raise AssertionError('selected attachment order or IDs differ from the persisted input')
                    output_path = json.dumps('/workspace/' + state['result_file'], ensure_ascii=False)
                    prompt = '只需用文件工具读取本次附件“任务输入.json”，取得 nonce、a、b。计算 a+b。输出文件的完整绝对路径以 JSON 字符串精确给出：' + output_path + '。必须逐字保留此路径及完整文件名，不得缩短、改名或省略任何字符；使用文件工具写入该完整绝对路径，内容恰为 ATTACHMENT_VERIFIED:<nonce>:<sum>，替换占位符为文件中的nonce和计算结果。写入后必须从同一个完整绝对路径 ' + output_path + ' 读回并核验。其它图片、二进制和文本是上传校验样本，无需分析或读取大文件。'
                    state.setdefault('submission_key', secrets.token_hex(16))
                    state['prompt'] = prompt
                    save_json(state_path, state)
                    me = (await api('/me'))['body']
                    await page.evaluate("input=>sessionStorage.setItem('cloud-agent-pending:'+input.owner+':'+input.workspace,JSON.stringify({key:input.key,message:input.prompt,attachment_ids:input.ids}))", {'owner': me['id'], 'workspace': workspace, 'key': state['submission_key'], 'prompt': prompt, 'ids': ids})
                    await page.locator('#prompt').fill(prompt)
                    task_started = time.monotonic()
                    state.setdefault('submitted_at', time.time())
                    save_json(state_path, state)
                    async with page.expect_response(lambda response: response.url.endswith('/runs') and response.request.method == 'POST', timeout=15000) as accepted:
                        await page.locator('#submit').click()
                    response = await accepted.value
                    body = await response.json()
                    if response.status != 202:
                        raise AssertionError('task with persisted attachments was not accepted')
                    wire = response.request.post_data_json
                    if response.request.headers.get('idempotency-key') != state['submission_key'] or wire.get('message') != prompt or wire.get('attachment_ids') != ids:
                        raise AssertionError('selected attachments were omitted from the task context')
                    state['task_id'] = body['task']['id']
                    save_json(state_path, state)
                    check('one_durable_task_with_attachment_ids', task_id=state['task_id'], admission_seconds=round(time.monotonic() - task_started, 3))
                    await page.reload()
                await expect(page.locator('#app')).to_be_visible()
                await page.get_by_role('button', name=workspace[:8], exact=True).click()
                await page.wait_for_function("id=>{const task=document.querySelector('[data-task-id=\"'+id+'\"]');return Boolean(task&&['completed','failed','unknown'].includes(task.dataset.state));}", arg=state['task_id'], timeout=600000)
                result = (await api('/workspaces/' + workspace))['body']
                task = next(task for task in result['tasks'] if task['id'] == state['task_id'])
                if task['state'] != 'completed':
                    check('actual_task_not_completed', state=task['state'], reason=task.get('error', ''))
                    raise AssertionError('actual agent task did not complete; retain state and diagnose')
                if binding_of(result['workspace']) != state['binding']:
                    raise AssertionError('completed task changed the pinned Agent/model binding')
                artifact_link = page.locator('#artifacts a[href*="/' + state['task_id'] + '/"]').filter(has_text=state['result_file'])
                await expect(artifact_link).to_have_count(1, timeout=30000)
                async with page.expect_download() as artifact:
                    await artifact_link.click()
                target = args.output / state['result_file']
                await (await artifact.value).save_as(str(target))
                if target.read_text().strip() != state['expected']:
                    raise AssertionError('artifact did not contain the undisclosed input calculation')
                model = result['workspace']['model']
                check('actual_attachment_task_artifact', workspace_id=workspace, task_id=state['task_id'], agent_kind=result['workspace']['agent_kind'], model=model.get('model'), deployment_id=model.get('deployment_id'), instance_epoch=model.get('instance_epoch'), sha256=digest(target), observed_seconds_since_submission=round(time.time() - state.get('submitted_at', time.time()), 3))
            await page.screenshot(path=str(args.output / (args.phase + '-desktop.png')), full_page=True)
            await page.set_viewport_size({'width': 390, 'height': 844})
            geometry = await page.evaluate('() => ({width:document.documentElement.scrollWidth,viewport:innerWidth})')
            if geometry['width'] > geometry['viewport']:
                raise AssertionError('mobile layout overflowed horizontally')
            await page.locator('#add-file').scroll_into_view_if_needed()
            await expect(page.locator('#add-file')).to_be_in_viewport()
            await expect(page.locator('#add-image')).to_be_in_viewport()
            await page.screenshot(path=str(args.output / (args.phase + '-mobile.png')), full_page=True)
            check('desktop_mobile_layout', **geometry)
        except Exception as error:
            check('failure', failure_type=type(error).__name__, frames=[{'file': Path(frame.filename).name, 'line': frame.lineno} for frame in traceback.extract_tb(error.__traceback__)])
            await page.screenshot(path=str(args.output / (args.phase + '-failure.png')), full_page=True)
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
