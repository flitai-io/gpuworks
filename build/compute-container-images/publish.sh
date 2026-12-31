#!/bin/bash
# publish.sh <registry/repository> <image id>...: builds the images and pushes
# them under the tags the server offers (internal/server/computecontainer/
# official_images.go), after test.sh passed. A tag that is there already is
# left alone: published tags never change, a new build gets the next -rN.
# The docker client must be logged in to the registry (DOCKER_CONFIG).
set -euo pipefail
cd "$(dirname "$0")"
repository=$1; shift
offered=../../internal/server/computecontainer/official_images.go
tag_of() { sed -n "s/.*ID: \"$1\", Image: officialRepository + \":\([^\"]*\)\".*/\1/p" "$offered"; }

for id in "$@"; do
	tag=$(tag_of "$id")
	[ -n "$tag" ] || { echo "$id is not among the images the server offers" >&2; exit 2; }
	if found=$(docker buildx imagetools inspect "$repository:$tag" 2>&1); then
		echo "$repository:$tag is published already"
		continue
	fi
	case "$found" in
	*"not found"* | *"does not exist"* | *NAME_UNKNOWN* | *MANIFEST_UNKNOWN*) ;;
	*) echo "cannot tell whether $repository:$tag is there: $found" >&2; exit 1 ;;
	esac
	# Some registries refuse the attestations BuildKit adds.
	docker build -q --provenance=false --sbom=false --platform linux/amd64 --build-context licence=../.. --target "$id" \
		${APT_MIRROR:+--build-arg APT_MIRROR="$APT_MIRROR"} ${PIP_INDEX_URL:+--build-arg PIP_INDEX_URL="$PIP_INDEX_URL"} \
		${MOZILLA_APT:+--build-arg MOZILLA_APT="$MOZILLA_APT"} \
		${TORCH_WHEELS:+--build-arg TORCH_WHEELS="$TORCH_WHEELS"} -t "$repository:$tag" .
	docker push -q "$repository:$tag"
done
