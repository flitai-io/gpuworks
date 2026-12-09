#!/bin/sh
set -eu

# Both MR pipelines build the exact executable used in the signed packages.
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
export CGO_ENABLED=0 GPUWORKS_TEST_STRICT=1
export GPUWORKS_HOSTED_AGENT_BIN="$out/cloud-agent"
export GPUWORKS_TEMPLATE_BUILDER="$out/template-builder"
(
    cd plugins/cloud-agent
    go test -timeout 5m ./...
    go build -o "$GPUWORKS_HOSTED_AGENT_BIN" ./cmd/cloud-agent
    go build -o "$GPUWORKS_TEMPLATE_BUILDER" ./runtime/template-builder
)
if ! go test -count=1 -v -timeout 5m -run '^TestHostedAgent' ./internal/testenv/extplugin > "$out/host.log" 2>&1; then
    cat "$out/host.log"
    exit 1
fi
cat "$out/host.log"
for name in InstallsAndServesAdmin OfflineInstall UpgradeRejectsSavedConfigBeforeHealthGate; do
    grep -q "^--- PASS: TestHostedAgent$name (" "$out/host.log"
done
if grep -q -- '--- SKIP:' "$out/host.log"; then exit 1; fi
python3 -B -m unittest discover -s plugins/cloud-agent/offline
python3 -B -m unittest discover -s plugins/cloud-agent/runtime -p test_build_hermes_oci.py
