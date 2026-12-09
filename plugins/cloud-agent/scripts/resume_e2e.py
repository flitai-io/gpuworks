#!/usr/bin/env python3
"""Continue a real idle/resume acceptance run without recreating its task/files."""
import argparse
import asyncio
import hashlib
import json
import re
import time
from pathlib import Path
from playwright.async_api import async_playwright, expect


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--previous', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    credentials = json.loads(args.credentials.read_text())
    previous = json.loads((args.previous / 'evidence.json').read_text())
    filename = previous['result_file']
    original = (args.previous / filename).read_bytes()
    args.output.mkdir(mode=0o700, parents=True, exist_ok=True)
    evidence = {'started_at': time.time(), 'previous': str(args.previous), 'checks': []}
    started = time.monotonic()

    def check(name, **facts):
        evidence['checks'].append({'name': name, 'timestamp': time.time(), 'elapsed_seconds': round(time.monotonic() - started, 3), **facts})
        (args.output / 'evidence.json').write_text(json.dumps(evidence, indent=2))

    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(accept_downloads=True, viewport={'width': 1440, 'height': 1050})
        portal = await context.new_page()
        try:
            await portal.goto('http://127.0.0.1:28842')
            await portal.locator('#email').fill(credentials['portal']['email'])
            await portal.locator('#password').fill(credentials['portal']['password'])
            check('fixed_version_initial_entry_started')
            await portal.locator('#login').click()
            await expect(portal.locator('#state')).to_contain_text('已唤醒', timeout=180000)
            check('same_workspace_owner_access_ready')
            catalog = await portal.evaluate("async () => (await fetch('/api/v1/workspaces')).json()")
            workspace = catalog[0]['id']
            if workspace != previous['actual_metric_samples'][0]['workspace_id']:
                raise AssertionError('acceptance workspace changed')
            await expect(portal.locator('#files')).to_contain_text(filename)
            async with portal.expect_download() as restored:
                await portal.locator('#files a').filter(has_text=filename).click()
            target = args.output / 'restored-result.txt'
            await (await restored.value).save_as(str(target))
            if target.read_bytes() != original:
                raise AssertionError('original task result changed across resume')
            check('original_result_after_actual_idle_resume', sha256=hashlib.sha256(original).hexdigest())
            async with portal.expect_download(timeout=90000) as before:
                await portal.locator('#agent-export').click()
            await (await before.value).save_as(str(args.output / 'native-before.json'))
            history_before = json.loads((args.output / 'native-before.json').read_text())
            check('fixed_version_idle_observation_started')
            deadline = time.monotonic() + 240
            while time.monotonic() < deadline:
                response = await portal.wait_for_event('response', predicate=lambda r: r.url.endswith('/api/v1/workspaces/' + workspace) and r.request.method == 'GET' and r.status == 200, timeout=15000)
                detail = await response.json()
                if detail['lease']['state'] == 'stopped':
                    break
            else:
                raise AssertionError('fixed version did not reach stopped')
            async with portal.expect_download() as archived:
                await portal.locator('#artifacts a').filter(has_text=filename).first.click()
            await (await archived.value).save_as(str(args.output / 'paused-archive.txt'))
            paused = await portal.evaluate("async id => (await (await fetch('/api/v1/workspaces/'+id)).json()).lease.state", workspace)
            if paused != 'stopped' or (args.output / 'paused-archive.txt').read_bytes() != original:
                raise AssertionError('paused archive changed or woke the lease')
            check('fixed_version_idle_pause_confirmed', archived_download_without_wake=True)
            wake_started = time.monotonic()
            check('fixed_version_user_resume_started')
            await portal.reload()
            await expect(portal.locator('#state')).to_contain_text('已唤醒', timeout=180000)
            check('fixed_version_user_resume_ready', user_visible_wait_seconds=round(time.monotonic() - wake_started, 3))
            async with portal.expect_download() as after_resume:
                await portal.locator('#files a').filter(has_text=filename).click()
            await (await after_resume.value).save_as(str(args.output / 'fixed-resume-result.txt'))
            if (args.output / 'fixed-resume-result.txt').read_bytes() != original:
                raise AssertionError('original result changed on fixed-version resume')
            prompt = 'Read /workspace/' + filename + ' using the read tool. Do not modify it. Reply with RESUME_VERIFIED: followed by its exact contents.'
            await portal.locator('#prompt').fill(prompt)
            async with portal.expect_response(lambda r: r.url.endswith('/chat') and r.request.method == 'POST', timeout=90000) as submitted:
                await portal.locator('#submit').click()
            if not (await submitted.value).ok:
                raise AssertionError('post-resume task rejected')
            await portal.reload()
            await expect(portal.locator('#app')).to_be_visible()
            await expect(portal.locator('#tasks p').first).to_contain_text('completed', timeout=300000)
            await expect(portal.locator('#messages .message').last).to_contain_text('RESUME_VERIFIED')
            await expect(portal.locator('#messages .message').last).to_contain_text(original.decode().strip())
            check('new_real_chat_after_resume', inference_after_resume_verified=True)
            async with portal.expect_download(timeout=90000) as after:
                await portal.locator('#agent-export').click()
            await (await after.value).save_as(str(args.output / 'native-after.json'))
            history_after = json.loads((args.output / 'native-after.json').read_text())
            if previous['input_file'] not in json.dumps(history_after) or prompt not in json.dumps(history_after):
                raise AssertionError('native session history did not retain original and new tasks')
            new_messages = history_after['messages'][len(history_before['messages']):]
            tools = [c.get('name') for m in new_messages for c in (m.get('content') if isinstance(m.get('content'), list) else []) if isinstance(c, dict) and c.get('type') == 'toolCall']
            read_ids = {c.get('id') for m in new_messages for c in (m.get('content') if isinstance(m.get('content'), list) else []) if isinstance(c, dict) and c.get('type') == 'toolCall' and c.get('name') == 'read' and filename in json.dumps(c.get('arguments', {}))}
            matching_results = [m for m in new_messages if m.get('role') == 'toolResult' and m.get('toolCallId') in read_ids and not m.get('isError')]
            if not read_ids or not matching_results:
                raise AssertionError('new read of the original result lacks a matching successful native toolResult')
            assistants = [m for m in new_messages if m.get('role') == 'assistant']
            if 'read' not in tools or not assistants:
                raise AssertionError('new native history did not prove a read tool call')
            last = assistants[-1]
            usage = {k: v for k, v in (last.get('usage') or {}).items() if isinstance(v, (int, float))}
            if not any(v > 0 for v in usage.values()):
                raise AssertionError('new native usage was not reported')
            check('native_history_and_binding_preserved', matching_read_results=len(matching_results), tools=tools, provider=last.get('provider'), model=last.get('model'), api=last.get('api'), usage=usage)
            await portal.screenshot(path=str(args.output / 'portal-resumed.png'), full_page=True)
            core = await context.new_page()
            await core.goto('http://127.0.0.1:28840')
            await core.locator('input[autocomplete=username]').fill(credentials['core']['username'])
            await core.locator('input[autocomplete=current-password]').fill(credentials['core']['password'])
            await core.locator('button[type=submit]').click()
            await expect(core.locator('input[autocomplete=current-password]')).to_have_count(0)
            await core.goto('http://127.0.0.1:28840/plugins/cloud-agent')
            iframe = core.locator("iframe[title='云端 Agent']")
            inner = await (await iframe.element_handle()).content_frame()
            await expect(inner.locator('#running')).to_have_text('1', timeout=15000)
            if await inner.locator('#configuration').get_attribute('open') is not None:
                await inner.locator('#configuration summary').click()
            await inner.evaluate('() => window.scrollTo(0,0)')
            await expect(inner.locator('h1')).to_be_visible()
            await core.screenshot(path=str(args.output / 'monitor-resumed.png'), full_page=True)
            await portal.locator('#logout').click()
            await expect(portal.locator('#auth')).to_be_visible()
            check('logout_revoked_portal_session')
        except Exception as error:
            check('failure', failure_type=type(error).__name__)
            await portal.screenshot(path=str(args.output / 'failure.png'), full_page=True)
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
