# syntax=docker/dockerfile:1.7
# Supply the shipping spark-max launcher source with --build-context pico-src=...
FROM --platform=$BUILDPLATFORM golang:1.26-bookworm@sha256:3b99e9aac875be108f84977411858dff8155b1ee26f154a4c025139f7b3353ff AS build
WORKDIR /src
COPY --from=pico-src go.mod main.go engineargs.go fleet.go gid.go metrics.go peers.go ring.go supervise.go ./
COPY launcher.sha256 picolaunch.patch /tmp/
RUN sha256sum -c /tmp/launcher.sha256 && git apply /tmp/picolaunch.patch
COPY childargs/ ./childargs/
COPY launchertest/integration_test.go ./
RUN go test -tags=pico_launcher ./... -run '^TestPico' && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /out/picolaunch .

FROM swr.cn-southwest-2.myhuaweicloud.com/gpuworks/pico-dgx-ds4@sha256:266525ce7d23e9ae0d3eff14479bbaaf180dbf534093eb8625d23dc70e30b1e6
COPY --from=build --chmod=0755 /out/picolaunch /opt/pico/picolaunch
