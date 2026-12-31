#!/bin/bash
# test.sh <ssh image> <code image> <desktop image> <torch image>: what the images promise (README.md),
# checked in containers of the local docker. Needs ssh and python3.
set -euo pipefail
ssh_image=$1 code_image=$2 desktop_image=$3 torch_image=$4
tmp=$(mktemp -d); ids=(); run=gwcc-image-test-$$
cleanup() { [ ${#ids[@]} -eq 0 ] || docker rm -fv "${ids[@]}" >/dev/null; docker volume rm -f "$run-access" "$run-open" >/dev/null; rm -rf "$tmp"; }
trap cleanup EXIT
fail() { echo "FAIL: $*" >&2; docker logs "${ids[-1]}" 2>&1 | tail -20 >&2; exit 1; }
ok() { echo "ok: $*"; }

ssh-keygen -q -t ed25519 -N '' -f "$tmp/key"
# put <access|open> <file>: replaces a file of an access directory by rename,
# as root, which is how the node does it; sshd refuses keys others may write.
put() {
	docker run --rm -i -v "$run-$1:/a" --entrypoint sh "$ssh_image" -c 'cat >/a/.new && chmod 644 /a/.new && mv /a/.new "/a/$1"' sh "$2"
}
put access authorized_keys <"$tmp/key.pub"
put open web_password_hash </dev/null
# The encoded argon2id hash of "correct horse", as internal/server/auth makes it.
printf '%s' '$argon2id$v=19$m=65536,t=1,p=4$iVuWYhQ89q7kAWtD7AQwww$tiIp5We9X0NGYhtoAqORK284KcCpURtESTszQvMk+JQ' | put access web_password_hash

start() { ids+=("$(docker run -d -v "$run-$1:/etc/gpuworks/access:ro" -e 'GREETING=two words' -p 127.0.0.1::22 -p 127.0.0.1::6901 -p 127.0.0.1::8080 -p 127.0.0.1::8888 "$2")"); }
port() { docker port "${ids[-1]}" "$1" | head -1 | sed 's/.*://'; }
login() { ssh -q -i "$tmp/key" -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -p "$(port 22)" root@127.0.0.1 "$@"; }
until_ok() { for _ in $(seq 40); do "$@" >/dev/null 2>&1 && return; sleep 0.5; done; return 1; }

for image in "$ssh_image" "$code_image" "$desktop_image" "$torch_image"; do
	docker run --rm --entrypoint sh "$image" -c '! ls /etc/ssh/ssh_host_* 2>/dev/null' || { echo "FAIL: $image holds host keys" >&2; exit 1; }
	docker run --rm --entrypoint sh "$image" -c 'cd /usr/share/doc/gpuworks-container && test -s LICENSE && test -s NOTICE' || { echo "FAIL: $image has no licences" >&2; exit 1; }
done
ok "no host keys in the images, and their licences"

start access "$ssh_image"
until_ok login true || fail "ssh with the key"
[ "$(login 'echo $GREETING')" = "two words" ] || fail "the container's environment in an ssh session"
[ "$(login 'echo $HF_HOME')" = /workspace/.cache/huggingface ] || fail "caches in /workspace"
ok "ssh, environment, caches"
# The node replaces the file while the container runs.
put access authorized_keys </dev/null
if login true; then fail "a removed key still gets in"; fi
put access authorized_keys <"$tmp/key.pub"
login true || fail "a key added while running"
ok "keys change without a restart"
docker restart -t 3 "${ids[-1]}" >/dev/null; until_ok login true || fail "ssh after a restart"
ok "restart"

start access "$code_image"
url="http://127.0.0.1:$(port 8080)"
until_ok curl -fsS --noproxy '*' "$url/healthz" || fail "code-server does not answer"
[ "$(curl -s --noproxy '*' -o /dev/null -w '%{http_code}' "$url/")" = 302 ] || fail "code-server asks for no login"
sign_in() { curl -s --noproxy '*' -o /dev/null -w '%{http_code}' --data-urlencode "password=$1" "$url/login"; }
[ "$(sign_in wrong)" = 200 ] || fail "a wrong password is not refused"
[ "$(sign_in 'correct horse')" = 302 ] || fail "the password is refused"
ok "code-server behind its password"
# Not "code-server": PID 1 has the start script among its arguments.
docker exec "${ids[-1]}" pkill -f /usr/lib/code-server; sleep 1
login true || fail "ssh once the web interface ended"
ok "the container outlives its web interface"

start access "$desktop_image"
url="http://127.0.0.1:$(port 6901)"
rm -f "$tmp/jar"
desktop() { curl -s --noproxy '*' -o /dev/null -w '%{http_code}' "$@" "$url/"; }
until_ok curl -fsS --noproxy '*' -u 'any:correct horse' "$url/" || fail "the desktop does not answer"
[ "$(desktop)" = 401 ] || fail "the desktop asks for no login"
[ "$(desktop -u any:wrong)" = 401 ] || fail "the desktop does not refuse a wrong password"
[ "$(desktop -u 'any:correct horse' -c "$tmp/jar")$(desktop -b "$tmp/jar")" = 200200 ] || fail "the desktop refuses the password or its cookie"
[ "$(desktop -b "$tmp/jar" -H 'Origin: http://elsewhere.example')" = 403 ] || fail "a page of another address uses the login"
until_ok docker exec "${ids[-1]}" pgrep -x xfdesktop || fail "the desktop's session does not start"
docker exec -e DISPLAY=:1 "${ids[-1]}" glxinfo -B >/dev/null || fail "OpenGL in the desktop"
docker exec "${ids[-1]}" grep -q libEGL_nvidia.so.0 /usr/share/glvnd/egl_vendor.d/10_nvidia.json || fail "an NVIDIA card would not be found"
ok "the desktop behind its password"

start access "$torch_image"
until_ok login true || fail "ssh to the PyTorch image"
[ "$(login 'python -c "import torch, torchvision; print(torch.version.cuda)"')" = 12.9 ] || fail "PyTorch in an ssh session"
ok "PyTorch in an ssh session"
url="http://127.0.0.1:$(port 8888)"
until_ok curl -fsS --noproxy '*' "$url/login" || fail "JupyterLab does not answer"
status() { curl -s --noproxy '*' -o /dev/null -w '%{http_code}' "$@"; }
jupyter_in() {
	rm -f "$tmp/jar"
	status -c "$tmp/jar" "$url/login"
	status -b "$tmp/jar" -c "$tmp/jar" --data-urlencode "password=$1" \
		--data-urlencode "_xsrf=$(awk '$6 == "_xsrf" {print $7}' "$tmp/jar")" "$url/login"
	status -b "$tmp/jar" "$url/api/contents"
}
[ "$(status "$url/api/contents")" = 403 ] || fail "JupyterLab shows files without a login"
[ "$(jupyter_in wrong)" = 200401403 ] || fail "JupyterLab does not refuse a wrong password"
[ "$(jupyter_in 'correct horse')" = 200302200 ] || fail "JupyterLab refuses the password"
ok "JupyterLab behind its password"

for image in "$code_image" "$desktop_image" "$torch_image"; do
	start open "$image"
	sleep 5
	[ "$(docker inspect -f '{{.State.Running}}' "${ids[-1]}")" = true ] || fail "a container without a web password stopped"
	for p in 6901 8080 8888; do
		if curl -sS -m 3 --noproxy '*' "http://127.0.0.1:$(port $p)/" >/dev/null 2>&1; then fail "a web interface runs without a password"; fi
	done
done
ok "no web interface without a password"
