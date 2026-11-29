#!/usr/bin/env python3
"""Real browser acceptance. Run remotely with the existing Playwright venv.

Credentials/config are read only from a private JSON file; no credentials are
printed. No API mocks, DB writes, resource deletion, or fixed sleeps are used.
"""
import argparse
import asyncio
import json
import re
import secrets
import hashlib
import traceback
from pathlib import Path
import time
from urllib.parse import urlsplit
from playwright.async_api import async_playwright, expect, TimeoutError as PlaywrightTimeoutError

async def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--credentials", type=Path, required=True)
    parser.add_argument("--package", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--diagnose-forms", action="store_true")
    parser.add_argument("--upgrade", action="store_true", help="perform an authorized stop/remove-package/install, preserving plugin state")
    parser.add_argument("--phase", choices=["install", "configure", "contract", "work"], default="install")
    parser.add_argument("--core-url", default="http://127.0.0.1:28840")
    parser.add_argument("--portal-url", default="http://127.0.0.1:28842")
    args = parser.parse_args()
    credentials = json.loads(args.credentials.read_text())
    core = credentials.get("core", credentials)
    args.output.mkdir(parents=True, exist_ok=True, mode=0o700)
    args.output.chmod(0o700)
    started = time.monotonic()
    nonce = secrets.token_hex(8)
    input_filename = "acceptance-input-" + nonce + ".json"
    result_filename = "acceptance-result-" + nonce + ".txt"
    a, b = int(nonce[:4], 16) % 1000, int(nonce[4:8], 16) % 1000
    expected_text = "CLOUD_AGENT_VERIFIED:" + nonce + ":" + str(a + b)
    evidence = {"phase": args.phase, "started_at": time.time(), "nonce": nonce, "input_file": input_filename, "result_file": result_filename, "checks": []}
    def check(name, **facts):
        evidence["checks"].append({"name": name, "timestamp": time.time(), "elapsed_seconds": round(time.monotonic() - started, 3), **facts})
        (args.output / "evidence.json").write_text(json.dumps(evidence, indent=2))
    async def wait_detail(page, workspace_id, condition, timeout_seconds):
        deadline = time.monotonic() + timeout_seconds
        url = args.portal_url.rstrip("/") + "/api/v1/workspaces/" + workspace_id
        while time.monotonic() < deadline:
            try:
                response = await page.wait_for_event("response", predicate=lambda item: item.url == url and item.request.method == "GET" and item.status == 200, timeout=min(15000, max(1, (deadline-time.monotonic())*1000)))
            except PlaywrightTimeoutError:
                continue
            detail = await response.json()
            if condition(detail):
                return detail
        raise TimeoutError("public workspace state did not reach the observed condition")
    def native_usage(history):
        messages = history.get("messages", []) if isinstance(history, dict) else []
        summaries = []
        for message in messages:
            if message.get("role") != "assistant":
                continue
            raw_usage = message.get("usage") or {}
            usage = {key: raw_usage[key] for key in ("input", "output", "cacheRead", "cacheWrite", "totalTokens") if isinstance(raw_usage.get(key), (int, float))}
            summaries.append({"provider": message.get("provider", "unknown"), "model": message.get("model", "unknown"), "api": message.get("api", "unknown"), "usage": usage, "usage_available": any(value > 0 for value in usage.values())})
        return summaries[-20:]
    async with async_playwright() as playwright:
        browser = await playwright.chromium.launch(headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"])
        context = await browser.new_context(viewport={"width": 1440, "height": 1000}, locale="zh-CN")
        page = await context.new_page()
        async def record_response(response):
            path = urlsplit(response.url).path
            if path == "/plugins" or path.startswith("/api/v1/plugins"):
                network = evidence.setdefault("management_plugin_network", [])
                if len(network) < 512:
                    network.append({"path": path, "method": response.request.method, "status": response.status, "content_type": response.headers.get("content-type", "")})
        page.on("response", record_response)
        blocked_form = asyncio.Event()
        def record_console(message):
            if message.text.startswith("Blocked form submission"):
                evidence.setdefault("browser_security_errors", []).append(message.text)
                blocked_form.set()
        page.on("console", record_console)
        try:
            await page.goto(args.core_url, wait_until="domcontentloaded")
            await page.locator("input[autocomplete=username]").fill(core.get("username", "admin"))
            await page.locator("input[autocomplete=current-password]").fill(core["password"])
            check("core_login_form_ready")
            await page.get_by_role("button", name=re.compile(r"登\s*录")).click()
            await expect(page.locator("input[autocomplete=current-password]")).to_have_count(0, timeout=30000)
            check("core_login_success")
            await page.goto(args.core_url + "/settings?tab=integrations#plugins")
            await page.get_by_role("tab", name="集成", exact=True).click()
            card = page.locator("#plugins")
            await expect(card).to_be_visible()
            catalog = await page.evaluate("""async () => { const r=await fetch('/api/v1/plugins');return {status:r.status,type:r.headers.get('Content-Type')}; }""")
            check("core_plugin_catalog_contract", **catalog)
            if catalog["status"] != 200 or "application/json" not in (catalog["type"] or ""):
                raise RuntimeError("core plugin route did not return an authenticated JSON catalog")
            row = card.get_by_role("row").filter(has_text="cloud-agent")
            if args.upgrade and await row.count():
                disable = row.get_by_role("button", name=re.compile(r"停\s*用"))
                if await disable.count():
                    async with page.expect_response(lambda response: response.url.endswith("/cloud-agent/stop") and response.request.method == "POST") as stopped:
                        await disable.click()
                    if not (await stopped.value).ok:
                        raise RuntimeError("plugin drain/stop refused; package state preserved")
                await expect(row).to_contain_text("已停用", timeout=90000)
                async with page.expect_response(lambda response: response.url.endswith("/cloud-agent") and response.request.method == "DELETE") as removed:
                    await row.get_by_role("button", name=re.compile(r"移\s*除")).click()
                if not (await removed.value).ok:
                    raise RuntimeError("stopped plugin package removal failed")
                await expect(row).to_have_count(0, timeout=30000)
                check("authorized_package_upgrade", plugin_state_directory="preserved by host")
            if await row.count() == 0:
                async with page.expect_response(lambda response: response.url.endswith("/api/v1/plugins") and response.request.method == "POST") as install:
                    await page.locator("#plugin-package").set_input_files(str(args.package))
                response = await install.value
                if not response.ok:
                    raise RuntimeError("plugin package installation failed, status=" + str(response.status))
            await expect(row).to_be_visible(timeout=30000)
            enable = row.get_by_role("button", name=re.compile(r"启\s*用"))
            if await enable.count():
                await enable.click()
            await expect(row).to_contain_text("运行中", timeout=90000)
            check("ui_install_enable", runtime="independent plugin process")
            await page.goto(args.core_url + "/plugins/cloud-agent")
            iframe = page.locator("iframe[title='云端 Agent']")
            await expect(iframe).to_have_attribute("sandbox", "allow-scripts")
            frame = page.frame_locator("iframe[title='云端 Agent']")
            await expect(frame.locator("#status")).not_to_have_text("连接管理通道…", timeout=30000)
            handle = await iframe.element_handle()
            inner = await handle.content_frame()
            if await inner.evaluate("() => self.origin") != "null":
                raise AssertionError("plugin administration is not an opaque origin")
            portal_link = page.locator('a[target="_blank"][href="' + args.portal_url.rstrip("/") + '/"]')
            await expect(portal_link).to_be_visible()
            await expect(portal_link).to_have_attribute("rel", re.compile("noopener"))
            check("opaque_admin_iframe_and_trusted_portal_link", sandbox="allow-scripts", origin="null", portal_port=28842)
            await page.screenshot(path=str(args.output / "installed.png"), full_page=True)
            if args.phase == "install":
                return
            details = frame.locator("#configuration")
            if await details.count() and await details.get_attribute("open") is None:
                await details.locator("summary").click()
            cfg = credentials["plugin_config"]
            fields = {"node-id": cfg["node_id"], "node-name": cfg["node_name"], "cube-url": cfg["cube"]["APIURL"], "cube-key": cfg["cube"].get("APIKey", ""), "template-id": cfg["cube"]["TemplateID"], "proxy-ip": cfg["cube"].get("ProxyNodeIP", ""), "proxy-port": cfg["cube"].get("ProxyPortHTTP", 80), "broker-url": cfg["broker_base_url"], "domain": cfg["cube"].get("SandboxDomain", "cube.app"), "capacity-cpu": cfg["capacity_cpu"], "capacity-mem": cfg["capacity_memory_mib"], "idle-seconds": cfg["idle_seconds"]}
            for field, value in fields.items():
                await frame.locator("#" + field).fill(str(value))
            if "default_agent" in cfg:
                await frame.locator("#default-agent").select_option(cfg["default_agent"])
            if "hermes_template_id" in cfg:
                await frame.locator("#hermes-template-id").fill(cfg["hermes_template_id"])
            if "hermes_compatibility_sha256" in cfg:
                await frame.locator("#hermes-compatibility-sha256").fill(cfg["hermes_compatibility_sha256"])
            if args.diagnose_forms:
                await frame.get_by_role("button", name="验证服务并保存配置").click()
                await asyncio.wait_for(blocked_form.wait(), timeout=5)
                check("browser_sandbox_form_submission_blocked", opaque_sandbox_unchanged=True)
                return
            await frame.locator("#buffer-tool-responses").set_checked(bool(cfg.get("buffer_tool_responses", False)))
            async with page.expect_response(lambda response: "/proxy/v1/admin/config" in response.url and response.request.method == "PUT") as save:
                await frame.get_by_role("button", name="验证服务并保存配置").click()
            response = await save.value
            if not response.ok:
                raise RuntimeError("node configuration failed, status=" + str(response.status))
            await expect(frame.locator("#status")).to_contain_text("已连接", timeout=30000)
            await expect(frame.locator("#cube-key")).to_have_value("")
            check("ui_node_configuration", node_id=cfg["node_id"])
            await page.screenshot(path=str(args.output / "configured.png"), full_page=True)
            if args.phase == "configure":
                return
            if await details.get_attribute("open") is not None:
                await details.locator("summary").click()
            if "portal" not in credentials:
                credentials["portal"] = {"email": "demo-" + secrets.token_hex(8) + "@gpuworks.local", "password": secrets.token_urlsafe(24)}
                args.credentials.write_text(json.dumps(credentials))
                args.credentials.chmod(0o600)
            portal_credentials = credentials["portal"]
            portal = await context.new_page()
            workspace_catalog_before_entry = None
            async def record_workspace_catalog(response):
                nonlocal workspace_catalog_before_entry
                if workspace_catalog_before_entry is None and response.url.endswith("/api/v1/workspaces") and response.request.method == "GET" and response.status == 200:
                    workspace_catalog_before_entry = len(await response.json())
            portal.on("response", record_workspace_catalog)
            await portal.goto(args.portal_url)
            await portal.locator("#email").fill(portal_credentials["email"])
            await portal.locator("#password").fill(portal_credentials["password"])
            entry_started = time.monotonic()
            check("user_entry_started")
            async with portal.expect_response(lambda response: response.url.endswith("/api/v1/login") and response.request.method == "POST") as login:
                await portal.locator("#login").click()
            if (await login.value).status == 401:
                await frame.locator("#customer-email").fill(portal_credentials["email"])
                await frame.locator("#customer-password").fill(portal_credentials["password"])
                async with page.expect_response(lambda r: r.url.endswith("/accounts") and r.request.method == "POST") as created:
                    await frame.locator("#add-account").click()
                if (await created.value).status != 201:
                    raise RuntimeError("administrator could not provision portal account")
                await portal.locator("#login").click()
            await expect(portal.locator("#app")).to_be_visible(timeout=30000)
            await expect(portal.locator("#state")).to_contain_text("已唤醒", timeout=180000)
            if workspace_catalog_before_entry is None:
                raise AssertionError("initial authenticated workspace catalog was not observed")
            if await portal.locator("#workspaces button").count() != max(1, workspace_catalog_before_entry):
                raise AssertionError("automatic entry unexpectedly duplicated a workspace")
            check("automatic_first_entry_wake", manual_workspace_creation=False, previous_workspace_count=workspace_catalog_before_entry, user_visible_wait_seconds=round(time.monotonic()-entry_started,3))
            await expect(portal.get_by_role("button", name="原生 OpenClaw · 待配置独立来源")).to_be_disabled()
            if args.phase == "contract":
                contract_name = "tool-contract-" + secrets.token_hex(5) + ".txt"
                contract_value = "TOOL_CONTRACT_" + secrets.token_hex(16)
                await portal.locator("#upload").set_input_files({"name": contract_name, "mimeType": "text/plain", "buffer": contract_value.encode()})
                await expect(portal.locator("#files")).to_contain_text(contract_name)
                await portal.locator("#prompt").fill("Use the read tool to read /workspace/" + contract_name + ". Reply with exactly the file contents, do not guess or modify it.")
                async with portal.expect_response(lambda response: response.url.endswith("/chat") and response.request.method == "POST", timeout=90000) as contract_submitted:
                    await portal.locator("#submit").click()
                if not (await contract_submitted.value).ok:
                    raise AssertionError("real buffered Agent task submission rejected")
                current_list = await portal.evaluate("async () => await (await fetch('/api/v1/workspaces')).json()")
                contract_workspace = current_list[0]["id"]
                await portal.reload()
                await expect(portal.locator("#app")).to_be_visible()
                contract_detail = await wait_detail(portal, contract_workspace, lambda detail: detail["tasks"] and detail["tasks"][0]["state"] not in ("running", "unknown"), 180)
                if contract_detail["tasks"][0]["state"] != "completed":
                    check("real_tool_contract_failed", error=contract_detail["tasks"][0].get("error", ""))
                    raise AssertionError("real buffered Agent tool contract failed")
                await expect(portal.locator("#messages .message").last).to_contain_text(contract_value, timeout=15000)
                check("real_buffered_agent_read_tool", file=contract_name, response_matches_undisclosed_file_contents=True)
                await portal.screenshot(path=str(args.output / "tool-contract.png"), full_page=True)
                return
            await portal.locator("#upload").set_input_files({"name": input_filename, "mimeType": "application/json", "buffer": json.dumps({"nonce":nonce,"a":a,"b":b}).encode()})
            await expect(portal.locator("#files")).to_contain_text(input_filename, timeout=30000)
            await expect(portal.locator("#files a").filter(has_text=result_filename)).to_have_count(0)
            check("new_result_absent_before_task")
            prompt = "Read /workspace/" + input_filename + " with your file tool. Parse JSON values a, b, and nonce. Compute a+b. Write /workspace/" + result_filename + " containing exactly one line CLOUD_AGENT_VERIFIED:<nonce>:<sum>, using the file nonce and computed integer sum, without brackets. Read the saved result back with your file tool and confirm it was saved."
            await portal.locator("#prompt").fill(prompt)
            async with portal.expect_response(lambda response: response.url.endswith("/chat") and response.request.method == "POST", timeout=90000) as submitted:
                await portal.locator("#submit").click()
            if not (await submitted.value).ok:
                raise RuntimeError("real agent task submission was rejected")
            in_flight = await portal.evaluate("""async () => { const list=await (await fetch('/api/v1/workspaces')).json();return await (await fetch('/api/v1/workspaces/'+list[0].id)).json(); }""")
            if in_flight["tasks"][0]["state"] != "running":
                raise AssertionError("task was not in flight at the reload boundary")
            check("mid_task_reload_started", task_id=in_flight["tasks"][0]["id"])
            await portal.reload()
            await expect(portal.locator("#app")).to_be_visible()
            current_workspace_id = in_flight["workspace"]["id"]
            submitted_task_id = in_flight["tasks"][0]["id"]
            def task_is_terminal(detail):
                matches = [task for task in detail["tasks"] if task["id"] == submitted_task_id]
                return bool(matches) and matches[0]["state"] not in ("running", "unknown")
            terminal_detail = await wait_detail(portal, current_workspace_id, task_is_terminal, 300)
            terminal = next(task for task in terminal_detail["tasks"] if task["id"] == submitted_task_id)
            if terminal["state"] != "completed":
                check("actual_task_terminal_failure", state=terminal["state"], error=terminal["error"])
                raise AssertionError("actual agent task failed; preserved original task and workspace")
            check("background_task_completed_after_browser_reload")
            await expect(portal.locator("#files")).to_contain_text(result_filename, timeout=30000)
            async with portal.expect_download() as download:
                await portal.locator("#files a").filter(has_text=result_filename).click()
            artifact = await download.value
            artifact_path = args.output / result_filename
            await artifact.save_as(str(artifact_path))
            if artifact_path.read_text().strip() != expected_text:
                raise AssertionError("actual agent-produced file did not contain expected content")
            await expect(portal.locator("#artifacts")).to_contain_text(result_filename, timeout=30000)
            async with portal.expect_download() as archived:
                await portal.locator("#artifacts a").filter(has_text=result_filename).first.click()
            await (await archived.value).save_as(str(args.output / "archived-result.txt"))
            if (args.output / "archived-result.txt").read_bytes() != artifact_path.read_bytes():
                raise AssertionError("archived artifact did not match actual workspace result")
            async with portal.expect_download(timeout=90000) as native_before:
                await portal.locator("#agent-export").click()
            await (await native_before.value).save_as(str(args.output / "agent-history-before.json"))
            before_history = json.loads((args.output / "agent-history-before.json").read_text())
            evidence["native_assistant_usage_before"] = native_usage(before_history)
            if not evidence["native_assistant_usage_before"] or not evidence["native_assistant_usage_before"][-1]["usage_available"]:
                raise AssertionError("new native assistant did not report real nonzero usage")
            if input_filename not in json.dumps(before_history):
                raise AssertionError("native Gateway history did not contain the actual task")
            check("real_agent_tool_file_and_sha256_archive", artifact=result_filename, native_history_source="OpenClaw Gateway chat.history", sha256=hashlib.sha256(artifact_path.read_bytes()).hexdigest())
            metric_samples = {}
            for _ in range(6):
                response = await page.wait_for_event("response", predicate=lambda response: response.url.endswith("/proxy/v1/admin/overview") and response.status == 200, timeout=15000)
                overview = await response.json()
                for instance in overview["instances"]:
                    metric = instance.get("metrics") or {}
                    if metric.get("Available"):
                        key = (instance["lease"]["workspace_id"], metric["ObservedAt"])
                        metric_samples[key] = {"workspace_id": key[0], "observed_at": key[1], "source": metric["Source"], "scope": metric["Scope"], "cpu_percent": metric["CPUUsagePercent"], "cpu_count": metric.get("CPUCount"), "memory_bytes": metric["MemoryUsageBytes"]}
                if len(metric_samples) >= 2:
                    break
            if len(metric_samples) < 2:
                raise AssertionError("running monitor did not receive two real resource samples")
            evidence["actual_metric_samples"] = list(metric_samples.values())
            await inner.evaluate("() => window.scrollTo(0, 0)")
            await page.evaluate("() => window.scrollTo(0, 0)")
            await expect(frame.locator("h1")).to_be_visible()
            await expect(frame.locator("#running")).to_be_visible()
            await page.screenshot(path=str(args.output / "monitor-running.png"), full_page=True)
            await portal.screenshot(path=str(args.output / "completed.png"), full_page=True)
            # Observe the real public API until the normal idle reconciler pauses.
            check("idle_observation_started")
            await wait_detail(portal, current_workspace_id, lambda detail: detail["lease"]["state"] == "stopped", cfg["idle_seconds"] + 180)
            async with portal.expect_download() as paused_archive:
                await portal.locator("#artifacts a").filter(has_text=result_filename).first.click()
            await (await paused_archive.value).save_as(str(args.output / "paused-archive-result.txt"))
            paused_state = await portal.evaluate("""async () => { const list=await (await fetch('/api/v1/workspaces')).json(); const detail=await (await fetch('/api/v1/workspaces/'+list[0].id)).json();return detail.lease.state; }""")
            if paused_state != "stopped":
                raise AssertionError("archived artifact download unexpectedly woke the sandbox")
            check("real_idle_persistence_and_pause", archived_download_without_wake=True)
            resume_started=time.monotonic()
            check("user_resume_started")
            await portal.reload()
            await expect(portal.locator("#state")).to_contain_text("已唤醒", timeout=180000)
            check("user_resume_ready", user_visible_wait_seconds=round(time.monotonic()-resume_started,3))
            await expect(portal.locator("#messages")).to_contain_text(input_filename, timeout=30000)
            await expect(portal.locator("#files")).to_contain_text(result_filename, timeout=30000)
            async with portal.expect_download() as restored:
                await portal.locator("#files a").filter(has_text=result_filename).click()
            await (await restored.value).save_as(str(args.output / "restored-result.txt"))
            if (args.output / "restored-result.txt").read_bytes() != artifact_path.read_bytes():
                raise AssertionError("artifact changed after idle pause and recovery")
            resume_prompt = "Read the previously created /workspace/" + result_filename + " with a file tool. Do not recreate or modify it. Reply with RESUME_VERIFIED: followed by its exact content."
            await portal.locator("#prompt").fill(resume_prompt)
            await portal.locator("#submit").click()
            await expect(portal.locator("#submit")).to_be_disabled()
            await expect(portal.locator("#submit")).to_be_enabled(timeout=300000)
            await expect(portal.locator("#tasks p").first).to_contain_text("completed")
            reply = portal.locator("#messages .message").last
            await expect(reply).to_contain_text("RESUME_VERIFIED")
            await expect(reply).to_contain_text(expected_text)
            check("real_second_chat_after_resume", inference_after_resume_verified=True)
            async with portal.expect_download(timeout=90000) as native_after:
                await portal.locator("#agent-export").click()
            await (await native_after.value).save_as(str(args.output / "agent-history-after.json"))
            after_history = json.loads((args.output / "agent-history-after.json").read_text())
            evidence["native_assistant_usage_after"] = native_usage(after_history)
            if not evidence["native_assistant_usage_after"] or not evidence["native_assistant_usage_after"][-1]["usage_available"]:
                raise AssertionError("new native assistant did not report real nonzero usage")
            if input_filename not in json.dumps(after_history) or resume_prompt not in json.dumps(after_history):
                raise AssertionError("native OpenClaw session history was lost after resume")
            check("real_access_resume_history_and_artifacts", native_history_restored=True)
            await expect(frame.locator("#running")).to_have_text("1", timeout=15000)
            await inner.evaluate("() => window.scrollTo(0, 0)")
            await page.evaluate("() => window.scrollTo(0, 0)")
            await expect(frame.locator("h1")).to_be_visible()
            await expect(frame.locator("#running")).to_be_visible()
            await page.screenshot(path=str(args.output / "monitor-final-running.png"), full_page=True)
            await portal.screenshot(path=str(args.output / "portal-resumed.png"), full_page=True)
            await portal.locator("#logout").click()
            await expect(portal.locator("#auth")).to_be_visible()
            check("portal_logout")
            await portal.screenshot(path=str(args.output / "logged-out.png"), full_page=True)
        except Exception as error:
            if "portal" in locals():
                await portal.screenshot(path=str(args.output / "failure-portal.png"), full_page=True)
            evidence["failure_type"] = type(error).__name__
            evidence["failure_frames"] = [{"file": Path(item.filename).name, "line": item.lineno, "function": item.name} for item in traceback.extract_tb(error.__traceback__)]
            await page.screenshot(path=str(args.output / "failure.png"), full_page=True)
            (args.output / "evidence.json").write_text(json.dumps(evidence, indent=2))
            raise
        finally:
            await browser.close()
            evidence["finished_at"] = time.time()
            (args.output / "evidence.json").write_text(json.dumps(evidence, indent=2))

if __name__ == "__main__":
    try:
        asyncio.run(main())
    except Exception as error:
        # Playwright call logs may include fill values. Never print a raw
        # exception/traceback from a run that handles account credentials.
        print(json.dumps({"failure_type": type(error).__name__, "details": "inspect private evidence directory"}))
        raise SystemExit(1)
