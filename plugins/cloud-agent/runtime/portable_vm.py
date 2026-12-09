#!/usr/bin/env python3
"""Prepare/launch one task-owned KVM VM with SLIRP; never modifies host networking.

Run under a bounded systemd service (MemorySwapMax=0). Preparation creates only
new files beneath --directory. Binaries/dependencies must already be extracted
under --runtime; this tool does not install, download, or start dockerd.
"""
import argparse
import fcntl
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import uuid


def run(args, env):
    command = [str(x) for x in args]
    loader = env.get("GPUWORKS_QEMU_LOADER")
    if loader:
        command = [loader, "--library-path", env["LD_LIBRARY_PATH"], *command]
    subprocess.run(command, check=True, env=env, timeout=60)


def kvm_probe():
    with open("/dev/kvm", "rb+", buffering=0) as kvm:
        if fcntl.ioctl(kvm, 0xAE00, 0) != 12:
            raise RuntimeError("KVM API version 12 required")
        vm = fcntl.ioctl(kvm, 0xAE01, 0)
        os.close(vm)


def bounded_cgroup():
    entries = Path("/proc/self/cgroup").read_text().splitlines()
    group = next((x[3:] for x in entries if x.startswith("0::")), None)
    if group is None:
        raise RuntimeError("cgroup v2 memory boundary required")
    cgroup = Path("/sys/fs/cgroup") / group.lstrip("/")
    if (cgroup / "memory.max").read_text().strip() == "max":
        raise RuntimeError("finite service MemoryMax required")
    if (cgroup / "memory.swap.max").read_text().strip() != "0":
        raise RuntimeError("service MemorySwapMax=0 required")


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("action", choices=["prepare", "launch", "command"])
    p.add_argument("--directory", type=Path, required=True)
    p.add_argument("--runtime", type=Path, required=True)
    p.add_argument("--base", type=Path, required=True)
    p.add_argument("--ssh-public-key", type=Path, required=True)
    p.add_argument("--name", required=True)
    p.add_argument("--ssh-port", type=int, required=True)
    p.add_argument("--api-port", type=int, required=True)
    p.add_argument("--guest-api-port", type=int, required=True)
    p.add_argument("--proxy-http-port", type=int, required=True)
    p.add_argument("--proxy-https-port", type=int, required=True)
    p.add_argument("--memory-mib", type=int, default=8192)
    p.add_argument("--cpus", type=int, default=4)
    p.add_argument("--cube-data", action="store_true")
    p.add_argument("--restricted-network", action="store_true")
    p.add_argument("--broker-port", type=int, default=0)
    args = p.parse_args()
    if not re.fullmatch(r"cloud-agent-[a-z0-9-]{1,48}", args.name):
        p.error("name must begin cloud-agent- and contain lowercase letters/digits/hyphens")
    if not 2048 <= args.memory_mib <= 32768 or not 1 <= args.cpus <= 8:
        p.error("VM must use 2..32 GiB RAM and 1..8 CPUs")
    if any(not 1024 <= x <= 65535 for x in (args.ssh_port, args.api_port, args.guest_api_port, args.proxy_http_port, args.proxy_https_port)):
        p.error("ports must be between 1024 and 65535")
    if args.restricted_network and not 1024 <= args.broker_port <= 65535:
        p.error("restricted network requires an explicit broker port")
    if args.broker_port and not 1024 <= args.broker_port <= 65535:
        p.error("broker port must be between 1024 and 65535")
    relay = Path(__file__).resolve().with_name('broker_relay.py')
    if args.broker_port and not relay.is_file():
        p.error("broker forwarding requires the bundled broker_relay.py")
    root, runtime = args.directory.resolve(), args.runtime.resolve()
    base = args.base.resolve(strict=True)
    if any("," in str(x) for x in (root, runtime, base)):
        p.error("QEMU paths must not contain commas")
    env = os.environ.copy()
    libs = [runtime / "usr/lib/x86_64-linux-gnu", runtime / "lib/x86_64-linux-gnu"]
    env["LD_LIBRARY_PATH"] = ":".join(map(str, libs))
    env["QEMU_MODULE_DIR"] = str(runtime / "usr/lib/x86_64-linux-gnu/qemu")
    loader = runtime / "usr/lib/x86_64-linux-gnu/ld-linux-x86-64.so.2"
    if loader.is_file():
        env["GPUWORKS_QEMU_LOADER"] = str(loader)
    binary = runtime / "usr/bin/qemu-system-x86_64"
    image_tool = runtime / "usr/bin/qemu-img"
    if args.action == "prepare":
        if root.exists():
            p.error("prepare refuses existing directory; preserve previous attempts")
        root.mkdir(parents=True, mode=0o700)
        key = args.ssh_public_key.read_text().strip()
        if "\n" in key or not key.startswith(("ssh-ed25519 ", "ssh-rsa ", "ecdsa-sha2-")):
            p.error("one SSH public key required")
        identity = str(uuid.uuid4())
        metadata = {"instance-id": args.name + "-" + identity, "local-hostname": args.name}
        userdata = {"users": [{"name": "ubuntu", "sudo": "ALL=(ALL) NOPASSWD:ALL", "shell": "/bin/bash",
                               "ssh_authorized_keys": [key], "lock_passwd": True}],
                    "ssh_pwauth": False, "disable_root": True,
                    "write_files": [{"path": "/etc/cloud-agent-cube-vm", "permissions": "0444",
                                     "content": identity + "\n"}],
                    "package_update": False, "package_upgrade": False}
        # JSON is YAML; all supplied values remain data.
        (root / "meta-data").write_text(json.dumps(metadata))
        (root / "user-data").write_text("#cloud-config\n" + json.dumps(userdata))
        (root / "manifest.json").write_text(json.dumps({"identity": identity, "name": args.name,
            "base": str(base), "isolation": "KVM VM / SLIRP user-mode network", "args": vars(args)},
            default=str, indent=2))
        run([image_tool, "create", "-f", "qcow2", "-F", "qcow2", "-b", base, root / "root.qcow2", "40G"], env)
        run([runtime / "usr/bin/genisoimage", "-output", root / "seed.iso", "-volid", "cidata",
             "-joliet", "-rock", root / "user-data", root / "meta-data"], env)
        if args.cube_data:
            fd = os.open(root / "cube-data.raw", os.O_CREAT | os.O_EXCL | os.O_WRONLY, 0o600)
            try:
                os.ftruncate(fd, 60 * 1024**3)
            finally:
                os.close(fd)
        print(json.dumps({"prepared": str(root), "identity": identity}))
        return
    manifest = json.loads((root / "manifest.json").read_text())
    saved = manifest["args"]
    for field in ("name", "ssh_port", "api_port", "guest_api_port", "memory_mib", "cpus", "cube_data", "proxy_http_port", "proxy_https_port", "restricted_network", "broker_port"):
        if saved.get(field) != getattr(args, field):
            p.error("launch arguments differ from prepared manifest: " + field)
    restriction = ",restrict=on" if args.restricted_network else ""
    if args.broker_port:
        # Model routing is independent of Internet access. Keep the same scoped
        # broker address when outbound networking is enabled or disabled.
        restriction += ",guestfwd=tcp:10.0.2.100:" + str(args.broker_port) + "-cmd:/usr/bin/python3 " + shlex.quote(str(relay)) + " --port " + str(args.broker_port)
    args_qemu = [str(binary), "-name", args.name, "-machine", "q35,accel=kvm", "-cpu", "host",
        "-smp", str(args.cpus), "-m", str(args.memory_mib), "-nodefaults", "-no-user-config",
        "-display", "none", "-serial", "file:" + str(root / "serial.log"), "-monitor", "none",
        "-L", str(runtime / "usr/share/qemu"), "-bios", str(runtime / "usr/share/seabios/bios.bin"),
        "-drive", "file=" + str(root / "root.qcow2") + ",if=virtio,format=qcow2",
        "-drive", "file=" + str(root / "seed.iso") + ",media=cdrom,readonly=on,format=raw",
        "-netdev", "user,id=net0,hostfwd=tcp:127.0.0.1:" + str(args.ssh_port) + "-:22,hostfwd=tcp:127.0.0.1:"
            + str(args.api_port) + "-:" + str(args.guest_api_port) + ",hostfwd=tcp:127.0.0.1:" + str(args.proxy_http_port) + "-:80,hostfwd=tcp:127.0.0.1:" + str(args.proxy_https_port) + "-:443" + restriction,
        "-device", "virtio-net-pci,netdev=net0,romfile=", "-device", "virtio-rng-pci",
        "-qmp", "unix:" + str(root / "qmp.sock") + ",server=on,wait=off",
        "-pidfile", str(root / "qemu.pid"), "-no-reboot"]
    if args.cube_data:
        args_qemu.extend(["-drive", "file=" + str(root / "cube-data.raw") + ",if=virtio,format=raw"])
    if loader.is_file():
        args_qemu = [str(loader), "--library-path", env["LD_LIBRARY_PATH"], *args_qemu]
    if args.action == "command":
        print(json.dumps({"argv": args_qemu, "environment": {k: env[k] for k in ("LD_LIBRARY_PATH", "QEMU_MODULE_DIR")}}))
        return
    bounded_cgroup()
    kvm_probe()
    if (root / "qemu.pid").exists() or (root / "qmp.sock").exists():
        p.error("existing VM PID/socket; inspect task-owned instance before any relaunch")
    if loader.is_file():
        # The explicit ELF loader's --library-path is sufficient for QEMU.
        # Do not contaminate native guestfwd child processes with these libs.
        env.pop("LD_LIBRARY_PATH", None)
    os.execve(args_qemu[0], args_qemu, env)


if __name__ == "__main__":
    main()
