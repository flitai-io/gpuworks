#!/usr/bin/env python3
"""Verify account isolation against a real, configured portal.

Run remotely after web_e2e.py has created the primary user's workspace.
The secondary account owns no sandbox. Credentials and evidence stay private.
"""

import argparse
import http.cookiejar
import json
import time
import urllib.error
import urllib.request
from pathlib import Path


def client():
    return urllib.request.build_opener(
        urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar())
    )


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--credentials", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--portal-url", default="http://127.0.0.1:28842")
    args = parser.parse_args()
    credentials = json.loads(args.credentials.read_text())
    primary_credentials = credentials["portal"]
    if "isolation_account" not in credentials:
        parser.error("provide two administrator-provisioned accounts in portal and isolation_account")
    secondary_credentials = credentials["isolation_account"]
    evidence = {"started_at": time.time(), "checks": []}
    args.output.mkdir(parents=True, exist_ok=False, mode=0o700)

    def request(session, path, method="GET", body=None, origin=None):
        data = None if body is None else json.dumps(body).encode()
        headers = {"Content-Type": "application/json"} if body is not None else {}
        if origin is not None:
            headers["Origin"] = origin
        req = urllib.request.Request(
            args.portal_url.rstrip("/") + "/api/v1" + path,
            data=data,
            headers=headers,
            method=method,
        )
        try:
            response = session.open(req, timeout=20)
        except urllib.error.HTTPError as error:
            response = error
        with response:
            raw = response.read(2 << 20)
            body = json.loads(raw) if raw and response.headers.get_content_type() == "application/json" else None
            return response.status, body

    def expect(name, actual, expected):
        evidence["checks"].append(
            {"name": name, "status": actual, "expected_status": expected}
        )
        (args.output / "evidence.json").write_text(json.dumps(evidence, indent=2))
        if actual != expected:
            raise RuntimeError(name + ": unexpected HTTP status " + str(actual))

    anonymous, primary, secondary = client(), client(), client()
    expect("anonymous_catalog", request(anonymous, "/workspaces")[0], 401)
    expect("anonymous_models", request(anonymous, "/models")[0], 401)
    expect(
        "primary_login",
        request(primary, "/login", "POST", primary_credentials)[0],
        200,
    )
    status, workspaces = request(primary, "/workspaces")
    expect("primary_workspace_catalog", status, 200)
    if not workspaces:
        raise RuntimeError("Run real browser acceptance before account isolation")
    workspace_id = workspaces[0]["id"]
    base = "/workspaces/" + workspace_id
    expect("owner_workspace_read", request(primary, base)[0], 200)

    status, _ = request(secondary, "/login", "POST", secondary_credentials)
    expect("public_registration_denied", request(anonymous, "/register", "POST", secondary_credentials)[0], 405)
    expect("secondary_login", status, 200)
    status, own = request(secondary, "/workspaces")
    expect("secondary_catalog", status, 200)
    if own:
        raise RuntimeError("Isolation account unexpectedly owns a workspace")

    reads = ["", "/export", "/agent-history", "/files", "/file?path=/workspace/private.txt",
             "/artifacts", "/artifacts/nonexistent/nonexistent"]
    for suffix in reads:
        expect("cross_owner_GET" + suffix, request(secondary, base + suffix)[0], 404)
    for suffix, body in (("/wake", {}), ("/chat", {"message": "must not execute"}),
                         ("/cancel", {})):
        expect("cross_owner_POST" + suffix,
               request(secondary, base + suffix, "POST", body)[0], 404)
    expect("cross_owner_file_write",
           request(secondary, base + "/file?path=/workspace/must-not-exist", "PUT", {})[0],
           404)
    expect("cross_origin_login",
           request(anonymous, "/login", "POST", {}, "http://different-origin.invalid")[0],
           403)
    expect("secondary_logout", request(secondary, "/logout", "POST", {})[0], 200)
    expect("logged_out_session", request(secondary, "/me")[0], 401)
    expect("primary_session_unchanged", request(primary, "/me")[0], 200)
    status, own = request(primary, "/workspaces")
    expect("primary_catalog_after_isolation", status, 200)
    if [item["id"] for item in own] != [item["id"] for item in workspaces]:
        raise RuntimeError("Isolation requests changed the primary workspace catalog")
    evidence.update({"completed_at": time.time(), "passed": True,
                     "secondary_sandbox_created": False})
    (args.output / "evidence.json").write_text(json.dumps(evidence, indent=2))
    print(json.dumps({"passed": True, "checks": len(evidence["checks"])}))


if __name__ == "__main__":
    main()
