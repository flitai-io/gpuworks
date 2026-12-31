#!/usr/bin/env python3
"""Real Chrome, isolated server/SQLite and diagnostic archives. Build the UI and
server, then run python3 test/e2e/settings_diagnostics.py --locale en.
No agent, model or GPU is required by this server-only case.
"""
import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import uuid

from local_browser_fixture import ADMIN_PASSWORD, Artifacts, LocalServer, ROOT, digest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/gpuworks")
    parser.add_argument("--artifact-dir", type=Path)
    parser.add_argument("--locale", choices=("zh", "en"), default="en")
    args = parser.parse_args()
    os.umask(0o077)
    run_id = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ") + "-" + uuid.uuid4().hex[:8]
    artifacts = Artifacts(args.artifact_dir or ROOT / "secrets/e2e" / run_id)
    artifacts.remember(ADMIN_PASSWORD)
    server = LocalServer(args.server_bin.resolve(), artifacts.private)
    runner = ROOT / "ui/tests/browser/diagnostics-retention.mjs"
    report = {"contract": "gpuworks/settings/diagnostics-retention", "run_id": run_id, "locale": args.locale,
              "lane": "local-real-server-sqlite", "timezone": "UTC", "status": "NOT_RUN", "retries": 0, "evidence": [],
              "working_tree": "dirty" if subprocess.check_output(["git", "status", "--porcelain"], cwd=ROOT) else "clean",
              "source_sha": subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=ROOT, text=True).strip(),
              "test_sha256": digest(Path(__file__)), "binary_sha256": digest(args.server_bin),
              "coverage_manifest_sha256": digest(ROOT / "test/e2e/coverage/settings-diagnostics.json"),
              "source_hashes": {str(runner.relative_to(ROOT)): digest(runner),
                                "test/e2e/local_browser_fixture.py": digest(ROOT / "test/e2e/local_browser_fixture.py")}}
    try:
        report["health"] = server.start()
        completed = subprocess.run(["node", str(runner), server.base, str(artifacts.directory), args.locale],
                                   env={**os.environ, "GPUWORKS_E2E_LOGIN_PASSWORD": ADMIN_PASSWORD},
                                   cwd=ROOT, check=True, capture_output=True, text=True)
        report.update(json.loads(completed.stdout))
        report["status"] = "PASS"
    except subprocess.CalledProcessError as error:
        report.update(status="FAIL_TEST", failure=artifacts.redact(error.stderr))
        raise
    finally:
        server.stop()
        report["evidence"].append({"layer": "cleanup", "owned_server_stopped": True})
        artifacts.write_json("report.json", report)
        artifacts.scan()
        print(artifacts.directory / "report.json")


if __name__ == "__main__":
    main()
