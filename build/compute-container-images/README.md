# Images for compute containers

The images the console offers when a compute container is created. One `Dockerfile`, one stage each:

| Stage | What is in it | Web interface |
| --- | --- | --- |
| `ssh` | Ubuntu 24.04, sshd, git, tmux, vim, Python 3 with pip and venv | none |
| `code` | `ssh` plus [code-server](https://github.com/coder/code-server) (MIT), VS Code in the browser; extensions come from Open VSX | port 8080 |
| `desktop` | `ssh` plus an XFCE desktop in the browser ([KasmVNC](https://github.com/kasmtech/KasmVNC), GPL-2.0), Firefox and Chinese fonts; an NVIDIA card draws its OpenGL programs through VirtualGL | port 6901 |
| `torch` | `ssh` plus PyTorch 2.13 and JupyterLab in `/opt/venv`, the Python of every session; amd64 only | port 8888 |

What every one of them keeps to:

- The user is root, as the console's SSH command expects. sshd takes public keys only, from
  `/etc/gpuworks/access/authorized_keys`. The node keeps that file up to date, so a key added or removed in the console
  counts at once.
- The web interface asks for the password chosen when the container was created
  (`/etc/gpuworks/access/web_password_hash`). Without one it does not start, because its port may be open to
  everybody; ssh and the console's terminal work all the same.
- The container stays up when its web interface ends.
- The caches of pip, conda, Hugging Face and ModelScope are in `/workspace`, the data volume, so the system disk stays
  small and changing cards stays quick.
- No host keys and no passwords are in an image. No GPU driver either: the container runtime brings the node's.

PyTorch is built for CUDA 12.9: one build that knows the Blackwell cards and still runs with the drivers of CUDA 12.
The CUDA packages it needs are pinned and installed in several layers of less than 1 GB each.

## Build and check

```sh
cd build/compute-container-images
docker build --build-context licence=../.. --target ssh  --build-arg APT_MIRROR=mirrors.aliyun.com -t gpuworks-cc-dev:ssh .
docker build --build-context licence=../.. --target code --build-arg APT_MIRROR=mirrors.aliyun.com -t gpuworks-cc-dev:code .
docker build --build-context licence=../.. --target desktop --build-arg APT_MIRROR=mirrors.aliyun.com \
  --build-arg MOZILLA_APT=https://mirrors.ustc.edu.cn/mozilla/apt -t gpuworks-cc-dev:desktop .
docker build --build-context licence=../.. --target torch --build-arg APT_MIRROR=mirrors.aliyun.com \
  --build-arg PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple \
  --build-arg TORCH_WHEELS=https://mirrors.aliyun.com/pytorch-wheels/cu129 -t gpuworks-cc-dev:torch .
./test.sh gpuworks-cc-dev:ssh gpuworks-cc-dev:code gpuworks-cc-dev:desktop gpuworks-cc-dev:torch
```

The mirrors are used while building only; the PyTorch wheels are checked against the digests of PyTorch's own files, and Firefox by Mozilla's signature. `test.sh` starts containers in the local docker and checks the points above.

## Publish

The tags are in `internal/server/computecontainer/official_images.go`; a published tag never changes, a new build gets the
next `-rN`. Run `test.sh` first, and for `torch` also a training step on a real GPU, and for `desktop` the renderer
`glxinfo -B` names in a terminal of the desktop there. Then, logged in to Huawei SWR:

```sh
./publish.sh swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-compute-container ssh code desktop torch
```

Copy what is there to Docker Hub and quay.io instead of building again, so that every registry has the same digest:

```sh
crane copy --platform linux/amd64 swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-compute-container:<tag> \
  docker.io/gpuworks/gpuworks-compute-container:<tag>
```

Nodes pull from Docker Hub or SWR, whichever is faster for them, so both must be public before a server offers a new tag.
