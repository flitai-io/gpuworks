#!/usr/bin/env python3
"""Read-only localhost Registry v2 view of one prebuilt, pinned OCI image layout.

Used only inside a task-owned VM to import the same offline image into native
sandbox managers. It never builds layers, accepts pushes or contacts a registry.
"""
import argparse
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import re
from urllib.parse import urlsplit


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--layout", type=Path, required=True)
    parser.add_argument("--manifest-digest", required=True)
    parser.add_argument("--port", type=int, default=5000)
    parser.add_argument("--repository", default="cloud-openclaw")
    args = parser.parse_args()
    if not re.fullmatch(r"sha256:[0-9a-f]{64}", args.manifest_digest):
        parser.error("pinned image manifest SHA256 required")
    if not re.fullmatch(r"[a-z][a-z0-9-]{0,63}", args.repository):
        parser.error("simple pinned repository name required")
    root = args.layout.resolve(strict=True)
    if json.loads((root / "oci-layout").read_text()).get("imageLayoutVersion") != "1.0.0":
        parser.error("OCI layout 1.0.0 required")

    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def do_HEAD(self):
            self.serve(False)

        def do_GET(self):
            self.serve(True)

        def serve(self, body):
            route = urlsplit(self.path).path
            if route in ("/v2", "/v2/"):
                self.send_response(200)
                self.send_header("Docker-Distribution-Api-Version", "registry/2.0")
                self.send_header("Content-Length", "2")
                self.end_headers()
                if body:
                    self.wfile.write(b"{}")
                return
            match = re.fullmatch(r"/v2/" + re.escape(args.repository) + r"/(manifests|blobs)/(pinned|sha256:[0-9a-f]{64})", route)
            if not match or (match[1] == "blobs" and match[2] == "pinned"):
                self.send_error(404)
                return
            digest = args.manifest_digest if match[2] == "pinned" else match[2]
            file = root / "blobs/sha256" / digest.split(":", 1)[1]
            if not file.is_file() or not file.resolve().is_relative_to(root):
                self.send_error(404)
                return
            size = file.stat().st_size
            mime = "application/octet-stream"
            if match[1] == "manifests":
                if size > 2 * 1024 * 1024:
                    self.send_error(413)
                    return
                content = file.read_bytes()
                if "sha256:" + hashlib.sha256(content).hexdigest() != digest:
                    self.send_error(500)
                    return
                mime = json.loads(content).get("mediaType", "application/vnd.oci.image.manifest.v1+json")
            start, end, code = 0, size - 1, 200
            requested = self.headers.get("Range")
            if requested:
                byte_range = re.fullmatch(r"bytes=(\d+)-(\d*)", requested)
                if not byte_range:
                    self.send_error(416)
                    return
                start = int(byte_range[1])
                end = min(int(byte_range[2]), size - 1) if byte_range[2] else size - 1
                if start > end:
                    self.send_error(416)
                    return
                code = 206
            length = end - start + 1
            self.send_response(code)
            self.send_header("Content-Type", mime)
            self.send_header("Content-Length", str(length))
            self.send_header("Docker-Content-Digest", digest)
            self.send_header("Accept-Ranges", "bytes")
            if code == 206:
                self.send_header("Content-Range", f"bytes {start}-{end}/{size}")
            self.end_headers()
            if body:
                with file.open("rb") as source:
                    source.seek(start)
                    while length:
                        block = source.read(min(length, 64 * 1024))
                        if not block:
                            return
                        self.wfile.write(block)
                        length -= len(block)

    ThreadingHTTPServer(("127.0.0.1", args.port), Handler).serve_forever()


if __name__ == "__main__":
    main()
