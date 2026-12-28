#!/usr/bin/env python3
"""The console's main operations on a throwaway server, for component changes.

ui/tests/browser/ui-flows.mjs holds the flows and says how they find controls.
This starts what they need: one isolated server per build, with its own database,
and a stand-in for the AutoDL API. No GPU, container runtime or existing server.

Run: python3 test/e2e/ui_flows.py                                      (this build)
     python3 test/e2e/ui_flows.py --compare-server-bin old/bin/gpuworks (both, compared)
"""
from __future__ import annotations

import argparse
import os
from pathlib import Path
import secrets
import signal
import subprocess
import sys
import tempfile

from local_browser_fixture import ADMIN_PASSWORD, LocalServer, ROOT
from provider_endpoint_defaults import AutoDLFixture


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--server-bin", type=Path, default=ROOT / "bin/gpuworks")
    parser.add_argument("--compare-server-bin", type=Path)
    parser.add_argument("--out", type=Path, default=ROOT / "ui-flows-report")
    parser.add_argument("--locales", default="zh,en")
    parser.add_argument("--flows")
    parser.add_argument("--accepted", type=Path)
    args = parser.parse_args()
    # A terminated run still stops its servers.
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    fixture = AutoDLFixture(secrets.token_hex(16))
    fixture.start()
    started = []
    try:
        with tempfile.TemporaryDirectory(prefix="gpuworks-ui-flows-") as work:
            try:
                for name, binary in (("head", args.server_bin), ("base", args.compare_server_bin)):
                    if binary is None:
                        continue
                    directory = Path(work) / name
                    directory.mkdir(mode=0o700)
                    # Model registration must not reach the public hub.
                    server = LocalServer(binary, directory, auto_check_updates=False,
                                         env_overrides={"GPUWORKS_USAGE_REPORT": "off", "HTTPS_PROXY": "http://127.0.0.1:9", "NO_PROXY": "127.0.0.1"})
                    started.append(server)
                    server.start()
                command = ["node", "tests/browser/ui-flows.mjs", "--base", started[0].base,
                           "--locales", args.locales, "--out", str(args.out.resolve())]
                if len(started) > 1:
                    command += ["--compare", started[1].base]
                if args.flows:
                    command += ["--flows", args.flows]
                if args.accepted:
                    command += ["--accepted", str(args.accepted.resolve())]
                # Secrets go through the environment, not the command line.
                return subprocess.run(command, cwd=ROOT / "ui", env={
                    **os.environ, "GPUWORKS_UI_CHECK_PASSWORD": ADMIN_PASSWORD,
                    "UI_FLOWS_AUTODL_ENDPOINT": fixture.endpoint, "UI_FLOWS_AUTODL_KEY": fixture.key}).returncode
            finally:
                for server in started:
                    server.stop()
    finally:
        fixture.stop()


if __name__ == "__main__":
    raise SystemExit(main())
