#!/usr/bin/env python3
"""Read-only browser layout verification; login may wake the existing workspace."""
import argparse
import asyncio
import json
import re
import time
import traceback
from pathlib import Path
from playwright.async_api import async_playwright, expect


async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--credentials', type=Path, required=True)
    parser.add_argument('--output', type=Path, required=True)
    args = parser.parse_args()
    secret = json.loads(args.credentials.read_text())
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    evidence = {'checks': []}
    def check(name, **facts):
        evidence['checks'].append({'name': name, 'timestamp': time.time(), **facts})
        (args.output / 'evidence.json').write_text(json.dumps(evidence, indent=2))
    async with async_playwright() as p:
        browser = await p.chromium.launch(headless=True)
        context = await browser.new_context(viewport={'width': 1440, 'height': 1000})
        portal = await context.new_page()
        try:
            await portal.goto('http://127.0.0.1:28842')
            await portal.locator('#email').fill(secret['portal']['email'])
            await portal.locator('#password').fill(secret['portal']['password'])
            await portal.locator('#login').click()
            await expect(portal.locator('#state')).to_contain_text('已唤醒', timeout=180000)
            await expect(portal.locator('#messages')).to_contain_text('RESUME_VERIFIED')
            geometry = await portal.evaluate("""() => ({height:document.documentElement.scrollHeight,viewport:innerHeight,width:document.documentElement.scrollWidth,clientWidth:innerWidth,panels:['messages','files','artifacts'].map(id=>{const e=document.getElementById(id);return {id,scroll:e.scrollHeight,client:e.clientHeight,overflow:getComputedStyle(e).overflowY}})})""")
            if geometry['height'] > geometry['viewport'] or geometry['width'] > geometry['clientWidth']:
                raise AssertionError('desktop workspace overflowed viewport')
            check('desktop_viewport_and_scroll_panels', **geometry)
            await portal.screenshot(path=str(args.output / 'portal-desktop.png'), full_page=True)
            await portal.set_viewport_size({'width': 390, 'height': 844})
            mobile = await portal.evaluate('() => ({width:document.documentElement.scrollWidth,viewport:innerWidth})')
            if mobile['width'] > mobile['viewport']:
                raise AssertionError('mobile workspace overflowed horizontally')
            await portal.screenshot(path=str(args.output / 'portal-mobile.png'), full_page=True)
            check('mobile_layout', **mobile)
            core = await context.new_page()
            await core.goto('http://127.0.0.1:28840')
            await core.locator('input[autocomplete=username]').fill(secret['core'].get('username', 'admin'))
            await core.locator('input[autocomplete=current-password]').fill(secret['core']['password'])
            await core.locator('button[type=submit]').click()
            await expect(core.locator('input[autocomplete=current-password]')).to_have_count(0)
            await core.goto('http://127.0.0.1:28840/plugins/cloud-agent')
            frame = core.frame_locator("iframe[title='云端 Agent']")
            await expect(frame.locator('#status')).not_to_have_text('连接管理通道…')
            handle = await core.locator("iframe[title='云端 Agent']").element_handle()
            inner = await handle.content_frame()
            if await frame.locator('#configuration').get_attribute('open') is not None:
                await frame.locator('#configuration summary').click()
            await inner.evaluate('() => window.scrollTo(0,0)')
            await expect(frame.locator('h1')).to_be_visible()
            check('opaque_monitor_and_portal_link', origin=await inner.evaluate('() => self.origin'), running=await frame.locator('#running').inner_text())
            await core.screenshot(path=str(args.output / 'monitor.png'), full_page=True)
            await portal.locator('#logout').click()
            await expect(portal.locator('#auth')).to_be_visible()
            status = await portal.evaluate("async () => (await fetch('/api/v1/me')).status")
            if status != 401:
                raise AssertionError('logout did not revoke the session')
            check('logout_revoked', status=status)
        except Exception as error:
            check('failure', failure_type=type(error).__name__, frames=[{'file': Path(f.filename).name, 'line':f.lineno} for f in traceback.extract_tb(error.__traceback__)])
            await portal.screenshot(path=str(args.output / 'failure.png'), full_page=True)
            raise
        finally:
            await context.close()
            await browser.close()


if __name__ == '__main__':
    try:
        asyncio.run(main())
    except Exception as error:
        print(json.dumps({'failure_type':type(error).__name__, 'details':'inspect private evidence directory'}))
        raise SystemExit(1)
