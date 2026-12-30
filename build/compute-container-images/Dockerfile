# The images GPUWorks offers for compute containers, one stage each:
#   ssh   Ubuntu with sshd and everyday tools
#   code  ssh plus code-server, VS Code in the browser
#   desktop ssh plus an XFCE desktop in the browser (KasmVNC)
#   torch ssh plus PyTorch (CUDA 12.9) and JupyterLab; amd64 only
# README.md says how to build and what they promise. No GPU driver is
# installed: the container runtime brings the node's.
ARG BASE_IMAGE=ubuntu:24.04

# This repository's LICENSE: --build-context licence=<directory that has it>.
FROM scratch AS licence

# What the three have in common. The licences go in last, so that a word
# changed in them does not build PyTorch's layers again.
FROM ${BASE_IMAGE} AS base
ARG APT_MIRROR=
ENV LANG=C.UTF-8 \
    NVIDIA_DRIVER_CAPABILITIES=compute,utility \
    HF_HOME=/workspace/.cache/huggingface \
    MODELSCOPE_CACHE=/workspace/.cache/modelscope \
    PIP_CACHE_DIR=/workspace/.cache/pip \
    CONDA_PKGS_DIRS=/workspace/.cache/conda
RUN set -eux; \
    src=/etc/apt/sources.list.d/ubuntu.sources; \
    cp "$src" /tmp/sources; \
    if [ -n "$APT_MIRROR" ]; then \
        sed -i -E "s#http://(archive|security|ports)\.ubuntu\.com#http://$APT_MIRROR#g" "$src"; \
    fi; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        openssh-server tini ca-certificates curl wget git tmux vim less htop rsync unzip \
        iproute2 procps python3 python3-pip python3-venv; \
    rm -rf /var/lib/apt/lists/*; \
    mv /tmp/sources "$src"; \
    rm -f /etc/ssh/ssh_host_*
COPY sshd.conf /etc/ssh/sshd_config.d/gpuworks.conf
COPY --chmod=0755 gpuworks-container /usr/local/bin/gpuworks-container
WORKDIR /workspace
EXPOSE 22
ENTRYPOINT ["/usr/bin/tini", "-g", "--", "/usr/local/bin/gpuworks-container"]

FROM base AS ssh
COPY --from=licence LICENSE /usr/share/doc/gpuworks-container/
COPY NOTICE /usr/share/doc/gpuworks-container/

FROM base AS code
ARG TARGETARCH
ARG CODE_SERVER_VERSION=4.146.0
ARG CODE_SERVER_SHA256_AMD64=e4825ae7afb441dfa63a4f579c121569de7c7958d2f35c3d18d803c8a3c7018f
ARG CODE_SERVER_SHA256_ARM64=485d87c3c8df5978a89419d4fed0b3e0604a9b203bd177c7effa47bf21055a97
ARG CODE_SERVER_URL=https://github.com/coder/code-server/releases/download
RUN set -eux; \
    case "$TARGETARCH" in \
        amd64) sha="$CODE_SERVER_SHA256_AMD64" ;; \
        arm64) sha="$CODE_SERVER_SHA256_ARM64" ;; \
    esac; \
    curl -fsSL --retry 5 -o /tmp/code-server.deb \
        "$CODE_SERVER_URL/v$CODE_SERVER_VERSION/code-server_${CODE_SERVER_VERSION}_$TARGETARCH.deb"; \
    echo "$sha  /tmp/code-server.deb" | sha256sum -c -; \
    dpkg -i /tmp/code-server.deb; \
    rm /tmp/code-server.deb
COPY --chmod=0755 gpuworks-code-server /usr/local/bin/gpuworks-code-server
COPY --from=licence LICENSE /usr/share/doc/gpuworks-container/
COPY NOTICE /usr/share/doc/gpuworks-container/
EXPOSE 8080
CMD ["/usr/local/bin/gpuworks-code-server"]

FROM base AS desktop-build
ARG APT_MIRROR=
RUN set -eux; \
    if [ -n "$APT_MIRROR" ]; then \
        sed -i -E "s#http://(archive|security|ports)\.ubuntu\.com#http://$APT_MIRROR#g" /etc/apt/sources.list.d/ubuntu.sources; \
    fi; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends gcc libc6-dev
COPY desktop-close-range.c /src/
RUN gcc -O2 -Wall -Werror -shared -fPIC -o /src/close-range.so /src/desktop-close-range.c

FROM base AS desktop
ARG TARGETARCH
ARG APT_MIRROR=
ARG KASMVNC_VERSION=1.5.2
ARG KASMVNC_SHA256_AMD64=89a5d1fbe9e032b122202be158a2b25f15c97e0a5b8dcf92a5e6835c7b7b2acd
ARG KASMVNC_SHA256_ARM64=4d680f3d1eb77fb155ae67af7f9fa25d7fbd38a7f69ae146784c7f738e2eed1a
ARG KASMVNC_URL=https://github.com/kasmtech/KasmVNC/releases/download
ARG VIRTUALGL_VERSION=3.1.5
ARG VIRTUALGL_SHA256_AMD64=df3f7788ce41b182a47c0d298e5cd6d2d63579522cb41825970b7726e825485e
ARG VIRTUALGL_SHA256_ARM64=9ac238e8a18c06d84ef65444a591a7a5bb4c4ce9e8cfdd92f8a2aea35edbb5d7
ARG VIRTUALGL_URL=https://github.com/VirtualGL/virtualgl/releases/download
ARG MOZILLA_APT=https://packages.mozilla.org/apt
# OpenGL, Vulkan and video coding by the card, next to CUDA.
ENV NVIDIA_DRIVER_CAPABILITIES=compute,utility,graphics,video \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/opt/VirtualGL/bin
RUN set -eux; \
    src=/etc/apt/sources.list.d/ubuntu.sources; \
    cp "$src" /tmp/sources; \
    if [ -n "$APT_MIRROR" ]; then \
        sed -i -E "s#http://(archive|security|ports)\.ubuntu\.com#http://$APT_MIRROR#g" "$src"; \
    fi; \
    case "$TARGETARCH" in \
        amd64) kasm="$KASMVNC_SHA256_AMD64" vgl="$VIRTUALGL_SHA256_AMD64" ;; \
        arm64) kasm="$KASMVNC_SHA256_ARM64" vgl="$VIRTUALGL_SHA256_ARM64" ;; \
    esac; \
    curl -fsSL --retry 8 --retry-all-errors -o /tmp/kasmvnc.deb \
        "$KASMVNC_URL/v$KASMVNC_VERSION/kasmvncserver_ubuntu_noble_${KASMVNC_VERSION}_$TARGETARCH.deb"; \
    curl -fsSL --retry 8 --retry-all-errors -o /tmp/virtualgl.deb \
        "$VIRTUALGL_URL/$VIRTUALGL_VERSION/virtualgl_${VIRTUALGL_VERSION}_$TARGETARCH.deb"; \
    echo "$kasm  /tmp/kasmvnc.deb" | sha256sum -c -; \
    echo "$vgl  /tmp/virtualgl.deb" | sha256sum -c -; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
        /tmp/kasmvnc.deb /tmp/virtualgl.deb nginx-light python3-argon2 \
        xfce4 xfce4-terminal mousepad ristretto file-roller thunar-archive-plugin dbus-x11 xdg-utils \
        adwaita-icon-theme-full fonts-noto-cjk fonts-dejavu-core \
        mesa-utils libegl1 libgl1-mesa-dri libglx-mesa0 mesa-vulkan-drivers vulkan-tools; \
    rm -rf /var/lib/apt/lists/* /tmp/*.deb; \
    rm -f /etc/ssl/private/ssl-cert-snakeoil.key /etc/ssl/certs/ssl-cert-snakeoil.pem; \
    mv /tmp/sources "$src"
# Ubuntu's own Firefox is a snap, which does not run in a container.
RUN set -eux; \
    install -d -m 0755 /etc/apt/keyrings; \
    curl -fsSL --retry 8 --retry-all-errors -o /etc/apt/keyrings/packages.mozilla.org.asc https://packages.mozilla.org/apt/repo-signing-key.gpg; \
    source="deb [signed-by=/etc/apt/keyrings/packages.mozilla.org.asc]"; \
    echo "$source $MOZILLA_APT mozilla main" >/etc/apt/sources.list.d/mozilla.list; \
    printf 'Package: firefox*\nPin: release o=namespaces/moz-fx-productdelivery-pr-38b5/repositories/mozilla\nPin-Priority: 1000\n' >/etc/apt/preferences.d/mozilla; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends -o Acquire::Retries=8 firefox firefox-l10n-zh-cn; \
    echo "$source https://packages.mozilla.org/apt mozilla main" >/etc/apt/sources.list.d/mozilla.list; \
    rm -rf /var/lib/apt/lists/*
COPY desktop-nginx.conf /etc/gpuworks-desktop/nginx.conf
COPY --from=desktop-build /src/close-range.so /usr/local/lib/gpuworks-desktop/close-range.so
COPY --chmod=0755 gpuworks-desktop gpuworks-desktop-login /usr/local/bin/
COPY --from=licence LICENSE /usr/share/doc/gpuworks-container/
COPY NOTICE /usr/share/doc/gpuworks-container/
# Names NVIDIA's EGL library to the programs that look for one. The NVIDIA
# Container Toolkit adds this file only when it is Docker's runtime, not for
# --gpus; without a card the library is missing and skipped.
COPY desktop-nvidia-egl.json /usr/share/glvnd/egl_vendor.d/10_nvidia.json
EXPOSE 6901
CMD ["/usr/local/bin/gpuworks-desktop"]

FROM base AS torch
ARG APT_MIRROR=
ARG PIP_INDEX_URL=https://pypi.org/simple
ARG TORCH_WHEELS=https://download.pytorch.org/whl/cu129
# pip reads these; a stalled download of a large wheel is common.
ARG PIP_DEFAULT_TIMEOUT=120
ARG PIP_RETRIES=10
ENV VIRTUAL_ENV=/opt/venv PATH=/opt/venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
RUN python3 -m venv /opt/venv
# The CUDA packages torch 2.13.0 asks for, over several layers of less than
# 1 GB each, so that a broken download costs little. pip check below finds a
# version that no longer fits.
RUN pip install --no-cache-dir --no-deps -i "$PIP_INDEX_URL" \
    nvidia-cudnn-cu12==9.20.0.48
RUN pip install --no-cache-dir --no-deps -i "$PIP_INDEX_URL" \
    nvidia-cublas-cu12==12.9.1.4 \
    nvidia-cufft-cu12==11.4.1.4
RUN pip install --no-cache-dir --no-deps -i "$PIP_INDEX_URL" \
    nvidia-cusparse-cu12==12.5.10.65 \
    nvidia-cusolver-cu12==11.7.5.82
RUN pip install --no-cache-dir --no-deps -i "$PIP_INDEX_URL" \
    nvidia-nccl-cu12==2.29.7 \
    nvidia-cusparselt-cu12==0.8.1 \
    nvidia-nvshmem-cu12==3.4.5 \
    nvidia-cuda-nvrtc-cu12==12.9.86 \
    nvidia-curand-cu12==10.3.10.19 \
    nvidia-nvjitlink-cu12==12.9.86 \
    nvidia-cuda-cupti-cu12==12.9.79 \
    nvidia-cuda-runtime-cu12==12.9.79 \
    nvidia-cufile-cu12==1.14.1.1 \
    nvidia-nvtx-cu12==12.9.79 \
    cuda-toolkit==12.9.1
RUN pip install --no-cache-dir -i "$PIP_INDEX_URL" triton==3.7.1 numpy==2.5.5 pillow==13.0.0 sympy==1.14.0 networkx==3.7
# TORCH_WHEELS may be a mirror; the digests are those of PyTorch's own files.
RUN pip install --no-cache-dir -i "$PIP_INDEX_URL" \
    "torch @ $TORCH_WHEELS/torch-2.13.0%2Bcu129-cp312-cp312-manylinux_2_28_x86_64.whl#sha256=df28741fcd89e3da7cce2d48cbe5299d6732d510ac20f5d422d0b85edf18c327" \
    "torchvision @ $TORCH_WHEELS/torchvision-0.28.0%2Bcu129-cp312-cp312-manylinux_2_28_x86_64.whl#sha256=909365f448f66daece26fcb827bbeec1c6f9b4934a2de232d1e95244baa5335b"
RUN pip install --no-cache-dir -i "$PIP_INDEX_URL" jupyterlab==4.7.0 ipywidgets && pip check
# torch.compile and packages without a wheel build C and C++ code.
RUN set -eux; \
    src=/etc/apt/sources.list.d/ubuntu.sources; \
    cp "$src" /tmp/sources; \
    if [ -n "$APT_MIRROR" ]; then \
        sed -i -E "s#http://(archive|security|ports)\.ubuntu\.com#http://$APT_MIRROR#g" "$src"; \
    fi; \
    apt-get update; \
    DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends gcc g++ make libc6-dev python3-dev; \
    rm -rf /var/lib/apt/lists/*; \
    mv /tmp/sources "$src"
COPY jupyter_server_config.py /etc/jupyter/jupyter_server_config.py
COPY --chmod=0755 gpuworks-jupyterlab /usr/local/bin/gpuworks-jupyterlab
COPY --from=licence LICENSE /usr/share/doc/gpuworks-container/
COPY NOTICE /usr/share/doc/gpuworks-container/
EXPOSE 8888
CMD ["/usr/local/bin/gpuworks-jupyterlab"]
