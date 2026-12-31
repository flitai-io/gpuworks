// Invoked by test/e2e/settings_diagnostics.py against a fresh local database.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { mkdir, readFile, rmdir } from 'node:fs/promises';
import { join } from 'node:path';
import { chromium } from 'playwright-core';

const [base, out, locale] = process.argv.slice(2);
const copy = async file => JSON.parse(await readFile(new URL(`../../src/i18n/locales/${locale}/${file}.json`, import.meta.url)));
const settings = await copy('settings');
const auth = await copy('auth');
const common = await copy('common');
const { background, bundle, debug } = settings.diagnostics;
const policyPath = '/api/v1/diagnostics/background-policy';
const bundlesPath = '/api/v1/diagnostics/bundles';
const sessionsPath = '/api/v1/diagnostics/debug-session';
const browser = await chromium.launch(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' });
try {
  const context = await browser.newContext({ viewport: { width: 1440, height: 960 }, locale: locale === 'zh' ? 'zh-CN' : 'en-US', timezoneId: 'UTC' });
  await context.addInitScript(lang => { if (window === window.top) localStorage.setItem('gpuworks.locale', lang); }, locale);
  const page = await context.newPage();
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const responseFor = (path, method) => page.waitForResponse(r => new URL(r.url()).pathname === path && r.request().method() === method);
  async function get(path) {
    const response = await page.request.get(base + path);
    assert.equal(response.status(), 200, path);
    return response.json();
  }
  async function archive(link, name) {
    const [download] = await Promise.all([page.waitForEvent('download'), link.click()]);
    const file = join(out, 'private', name + '.tar.gz');
    await download.saveAs(file);
    const names = execFileSync('tar', ['-tzf', file], { encoding: 'utf8' }).trim().split('\n');
    const manifest = names.find(path => path.endsWith('/manifest.json'));
    assert.ok(manifest, 'downloaded archive has a manifest');
    const read = path => execFileSync('tar', ['-xzOf', file, path], { encoding: 'utf8' });
    const rolling = names.find(path => path.endsWith('/debug/rolling/server.log'));
    return { hasRollingDebug: !!rolling && /level=DEBUG/.test(read(rolling)), manifest: JSON.parse(execFileSync('tar', ['-xzOf', file, manifest], { encoding: 'utf8' })),
      entries: names.map(path => path.slice(path.indexOf('/') + 1)) };
  }
  async function confirm(root, label, path, method) {
    await root.getByRole('button', { name: label, exact: true }).click();
    const confirmButton = page.getByRole('button', { name: common.actions.confirm, exact: true });
    const [response] = await Promise.all([responseFor(path, method), confirmButton.click()]);
    assert.ok(response.ok(), `${method} ${path} returned ${response.status()}`);
    return response;
  }
  await page.goto(base + '/settings#diagnostics');
  await page.getByRole('textbox', { name: auth.username, exact: true }).fill('admin');
  await page.getByLabel(auth.password, { exact: true }).fill(process.env.GPUWORKS_E2E_LOGIN_PASSWORD);
  await Promise.all([responseFor('/api/v1/auth/login', 'POST'), page.getByRole('button', { name: auth.submit, exact: true }).click()]);
  await page.goto(base + '/settings#diagnostics');
  const original = await get(policyPath);
  assert.equal(original.enabled, true);
  assert.deepEqual([original.retention_minutes, original.server_max_mib, original.agent_max_mib], [60, 100, 30]);
  const bgCard = page.locator('#background-debug-settings');
  await bgCard.getByRole('heading', { name: background.title, exact: true }).waitFor();
  const titles = [bundle.title, debug.title, background.title];
  assert.deepEqual((await page.getByRole('heading').allTextContents()).filter(text => titles.includes(text)), titles);
  await bgCard.getByRole('button', { name: background.edit, exact: true }).click();
  const dialog = page.getByRole('dialog');
  const serverField = dialog.getByRole('spinbutton', { name: background.server, exact: true });
  const agentField = dialog.getByRole('spinbutton', { name: background.agent, exact: true });
  assert.equal(await serverField.getAttribute('max'), '4096');
  assert.equal(await agentField.getAttribute('max'), '1024');
  await serverField.fill('4097');
  await dialog.getByRole('button', { name: background.save, exact: true }).click();
  assert.equal(await serverField.getAttribute('aria-invalid'), 'true');
  await serverField.fill('4096');
  await agentField.fill('1024');
  assert.equal(await dialog.getByRole('switch').count(), 0);
  assert.equal(await dialog.getByRole('combobox').count(), 0);
  assert.deepEqual(await get(policyPath), original);
  await dialog.screenshot({ path: join(out, 'policy-dialog.png') });
  const [put] = await Promise.all([responseFor(policyPath, 'PUT'), dialog.getByRole('button', { name: background.save, exact: true }).click()]);
  assert.ok(put.ok());
  const desired = { ...original, server_max_mib: 4096, agent_max_mib: 1024 };
  assert.deepEqual(await get(policyPath), desired);
  await page.reload();
  await bgCard.getByText(/4096 MiB/).waitFor();
  for (const width of [1440, 1280, 1024]) {
    await page.setViewportSize({ width, height: 960 });
    await page.screenshot({ path: join(out, `diagnostics-${width}.png`), fullPage: true });
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `page overflows at ${width}px`);
  }
  const policyWritePath = join(out, 'private/server-data/diagnostics/rolling/policy.json.new');
  await mkdir(policyWritePath);
  let failedLocal;
  try {
    await bgCard.getByRole('button', { name: background.edit, exact: true }).click();
    await dialog.getByRole('spinbutton', { name: background.retention }).fill('59');
    const [changed] = await Promise.all([responseFor(policyPath, 'PUT'), dialog.getByRole('button', { name: background.save, exact: true }).click()]);
    assert.ok(changed.ok(), 'global policy can be saved during a local recorder failure');
    failedLocal = await get(policyPath);
    assert.equal(failedLocal.local_apply_failed, true);
    assert.equal(failedLocal.retention_minutes, 59);
    await page.reload();
    await bgCard.getByText(background.localApplyFailed, { exact: true }).waitFor();
    assert.equal(await bgCard.getByRole('switch').isChecked(), true);
    await page.screenshot({ path: join(out, 'local-apply-error.png'), fullPage: true });
  } finally {
    await rmdir(policyWritePath);
  }
  await bgCard.getByText(background.localApplyFailed, { exact: true }).waitFor({ state: 'hidden' });
  assert.ok(!(await get(policyPath)).local_apply_failed);
  const [disabled] = await Promise.all([responseFor(policyPath, 'PUT'), bgCard.getByRole('switch', { name: background.title }).click()]);
  assert.ok(disabled.ok());
  const disabledPolicy = await get(policyPath);
  assert.equal(disabledPolicy.enabled, false);
  assert.ok(!disabledPolicy.local_apply_failed);
  await bgCard.getByText(background.disabled, { exact: true }).waitFor();
  const timed = page.locator('#timed-debug');
  const start = await confirm(timed, debug.start, sessionsPath, 'POST');
  assert.deepEqual(start.request().postDataJSON().deployment_ids, []);
  assert.deepEqual(start.request().postDataJSON().node_uuids, []);
  const { session } = await start.json();
  assert.ok(session.id && session.open);
  assert.equal(session.download_available, false);
  const stopped = await confirm(timed, debug.stop, sessionsPath, 'DELETE');
  const { session: ended } = await stopped.json();
  assert.equal(ended.id, session.id);
  assert.ok(!ended.record_only && ended.download_available);
  const sessionArchive = await archive(timed.getByRole('button', { name: debug.download, exact: true }), 'session');
  assert.equal(sessionArchive.manifest.id, session.id);
  const pack = page.locator('#diagnostics-bundle');
  await pack.getByText(bundle.emptyScope).waitFor();
  assert.equal(await pack.getByRole('switch', { name: bundle.doctor }).isDisabled(), true);
  const created = await confirm(pack, bundle.start, bundlesPath, 'POST');
  const request = created.request().postDataJSON();
  assert.deepEqual([request.deployment_ids, request.node_uuids, request.doctor, request.include_request_bodies], [[], [], false, false]);
  const { id } = await created.json();
  const downloaded = await archive(page.locator(`a[href="${bundlesPath}/${id}/download"]`), 'diagnostics');
  assert.ok(downloaded.entries.some(path => path.startsWith('db/')), 'platform snapshot');
  assert.ok(downloaded.hasRollingDebug, 'disabling future recording keeps earlier DEBUG available for collection');
  assert.ok(!downloaded.entries.some(path => /(^nodes\/|^instances\/|\/requests\/)/.test(path)), 'empty scope has no node, instance, or request body files');
  assert.deepEqual(errors, []);
  console.log(JSON.stringify({ browser_version: browser.version(), evidence: [
    { layer: 'ui', language: locale, widths: [1440, 1280, 1024], invalid_server_mib: 4097, background_has_raw_controls: false },
    { layer: 'request', policy: put.request().postDataJSON(), session: start.request().postDataJSON(), bundle: request },
    { layer: 'persistence', initial: original, persisted: desired, local_apply_failure: failedLocal, disabled_before_collection: disabledPolicy },
    { layer: 'runtime', archive_has_debug: downloaded.hasRollingDebug, bundle_entries: downloaded.entries, session_entries: sessionArchive.entries },
  ] }));
} finally {
  await browser.close();
}
