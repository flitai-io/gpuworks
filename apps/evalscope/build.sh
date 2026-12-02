#!/usr/bin/env bash
# Build the image of the EvalScope app: the patched EvalScope service with
# Eval Studio (README.md).
#
#   ./build.sh <evalscope-version> <image-tag>
#   ./build.sh 1.14.0 gpuworks/app-evalscope:1.14.0-r7
#
# Image revisions of 1.14.0: r1 = patches 0001-0002 (defaults, async tasks,
# task list and resume); r2 = r1 + 0003 (judge model block and judge defaults);
# r3 = r2 + 0004-0005 (custom datasets, dataset cache import and offline check,
# form defaults for timeout / max tokens, "disable thinking", long-run hints,
# ?lang= parameter); r4 = r3 + Eval Studio (studio/ and studio_service/, the
# default UI, `evalscope-studio serve`) + ifeval/ifbench/sandbox extras and NLTK
# punkt_tab; r5 = r4 + offline use: `evalscope-studio prepare-offline` (cache
# packs for air-gapped servers) and the datasets pinned by
# datasets-bundled.lock.json baked into the image (seeded into MODELSCOPE_CACHE
# at start); r6 = r5 + walkthrough fixes (abandoned sandbox creates, metric display,
# question-list refresh, library lists refresh on focus); r7 = r6 + patch 0007 and
# the studio's request entry: the whole app below GPUWORKS_BASE_PATH, the platform's
# identity header checked when GPUWORKS_IDENTITY_SECRET is set, cross-origin writes
# refused, security headers (sandboxed reports), safe markdown and report URLs; the
# image is named gpuworks/app-evalscope from r7 on. The revision is taken from the tag's -rN suffix (IMAGE_REVISION
# overrides it) and shown by Eval Studio's GET /api/v1/studio/info, which also
# reports <image-tag> itself (the image the offline command names).
#
# Steps: fetch the upstream source of tag v<version> and punkt_tab into the
# build context, build the `test` stage (patch applies, classic Web UI
# lint/vitest/drift/build, Eval Studio front end lint/typecheck/vitest/drift/
# build, upstream service tests, the patch's own tests, the studio's pytest
# suite, smoke tests of the installed packages), then the final image. Any
# failure stops the build; a patch that no longer applies to a new upstream
# version fails in the `source` stage.
#
# Environment overrides:
#   EVALSCOPE_SRC      local upstream source: a directory, or a .tar.gz/.zip archive
#                      (default: download the GitHub tag archive)
#   EVALSCOPE_SRC_URL  archive URL (default: GitHub tag archive of v<version>)
#   NLTK_PUNKT_TAB     local punkt_tab.zip (default: download NLTK_PUNKT_TAB_URL;
#                      either way its sha256 must match PUNKT_TAB_SHA256 below)
#   NLTK_PUNKT_TAB_URL default: nltk_data on GitHub
#   EVALSCOPE_DATASETS_SOURCE  the bundled datasets from a local cache directory (holding
#                      datasets/) or a prepare-offline pack instead of ModelScope; either
#                      way every file must match datasets-bundled.lock.json
#   PIP_INDEX_URL      PyPI index for the runtime and test stages (default: pypi.org)
#   NPM_REGISTRY       npm registry for both Web UI builds (default: registry.npmjs.org)
#   PYTHON_IMAGE       runtime base (default: python:3.12-slim)
#   NODE_IMAGE         Web UI build base, needs git (default: node:22-bookworm)
#   IMAGE_REVISION     revision shown by Eval Studio (default: the tag's -rN suffix)
#   BUILDER            docker buildx builder (default: "default", the local docker engine)
#   SKIP_TESTS=1       build the final image without the test stage
#   PUSH=1             push <image-tag> after a successful build
#   EXTRA_TAGS         more tags for the final image, space separated
set -euo pipefail

PUNKT_TAB_SHA256=e57f64187974277726a3417ca6f181ec5403676c717672eef6a748a7b20e0106

if [[ $# -ne 2 ]]; then
  sed -n '2,52p' "$0" | sed 's/^# \{0,1\}//'
  exit 2
fi
version="$1"
tag="$2"
if [[ ! "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+([a-z0-9.]*)?$ ]]; then
  echo "evalscope version must look like 1.14.0, got: $version" >&2
  exit 2
fi
revision="${IMAGE_REVISION:-}"
if [[ -z "$revision" && "$tag" =~ -(r[0-9]+)$ ]]; then
  revision="${BASH_REMATCH[1]}"
fi

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ctx="$(mktemp -d)"
trap 'rm -rf "$ctx"' EXIT

cp "$here/Dockerfile" "$here/NOTICE" "$here/datasets-bundled.lock.json" "$ctx/"
# The platform's identity golden vector, which the studio's tests verify against.
cp "$here/../../internal/server/appentry/testdata/identity_golden.json" "$ctx/identity_golden.json"
# Bundled datasets source: empty means "download from ModelScope" in the bundled-datasets stage.
mkdir "$ctx/datasets-source"
if [[ -n "${EVALSCOPE_DATASETS_SOURCE:-}" ]]; then
  if [[ -d "$EVALSCOPE_DATASETS_SOURCE/datasets" ]]; then
    echo ">> bundled datasets from directory $EVALSCOPE_DATASETS_SOURCE"
    cp -a "$EVALSCOPE_DATASETS_SOURCE/datasets" "$ctx/datasets-source/datasets"
  elif [[ -f "$EVALSCOPE_DATASETS_SOURCE" ]]; then
    echo ">> bundled datasets from pack $EVALSCOPE_DATASETS_SOURCE"
    tar -xzf "$EVALSCOPE_DATASETS_SOURCE" -C "$ctx/datasets-source" datasets
  else
    echo "EVALSCOPE_DATASETS_SOURCE must be a directory holding datasets/ or a prepare-offline pack" >&2
    exit 2
  fi
fi
cp -r "$here/patches" "$ctx/patches"
# Eval Studio sources, without local build products and dependencies.
tar -C "$here" --exclude=node_modules --exclude=dist --exclude=coverage \
  --exclude=__pycache__ --exclude=.pytest_cache --exclude='*.egg-info' --exclude=build \
  --exclude='studio_service/evalscope_studio/static' \
  -cf - studio studio_service | tar -C "$ctx" -xf -

# Upstream source -> $ctx/upstream-src.tar.gz with one top-level directory.
src="${EVALSCOPE_SRC:-}"
if [[ -z "$src" ]]; then
  url="${EVALSCOPE_SRC_URL:-https://github.com/modelscope/evalscope/archive/refs/tags/v${version}.tar.gz}"
  echo ">> downloading upstream source $url"
  curl -fL --retry 3 -o "$ctx/upstream-src.tar.gz" "$url"
elif [[ -d "$src" ]]; then
  echo ">> packing upstream source directory $src"
  tar -C "$(dirname "$src")" --exclude=node_modules --exclude=.git --exclude=evalscope/web/dist \
    -czf "$ctx/upstream-src.tar.gz" "$(basename "$src")"
elif [[ "$src" == *.zip ]]; then
  echo ">> repacking upstream source archive $src"
  mkdir "$ctx/unzip"
  (cd "$ctx/unzip" && python3 -c 'import sys, zipfile; zipfile.ZipFile(sys.argv[1]).extractall(".")' "$src")
  top="$(ls "$ctx/unzip")"
  tar -C "$ctx/unzip" -czf "$ctx/upstream-src.tar.gz" "$top"
  rm -rf "$ctx/unzip"
else
  cp "$src" "$ctx/upstream-src.tar.gz"
fi

# NLTK punkt_tab (BLEU, IFEval and IFBench tokenize with it; NLTK would download it at run time).
if [[ -n "${NLTK_PUNKT_TAB:-}" ]]; then
  cp "$NLTK_PUNKT_TAB" "$ctx/punkt_tab.zip"
else
  url="${NLTK_PUNKT_TAB_URL:-https://raw.githubusercontent.com/nltk/nltk_data/gh-pages/packages/tokenizers/punkt_tab.zip}"
  echo ">> downloading $url"
  curl -fL --retry 3 -o "$ctx/punkt_tab.zip" "$url"
fi
echo "${PUNKT_TAB_SHA256}  $ctx/punkt_tab.zip" | sha256sum -c -

build_args=(
  --build-arg "EVALSCOPE_VERSION=$version"
  --build-arg "IMAGE_REVISION=$revision"
  --build-arg "IMAGE_REF=$tag"
  --build-arg "PIP_INDEX_URL=${PIP_INDEX_URL:-https://pypi.org/simple}"
  --build-arg "NPM_REGISTRY=${NPM_REGISTRY:-https://registry.npmjs.org}"
  --build-arg "PYTHON_IMAGE=${PYTHON_IMAGE:-python:3.12-slim}"
  --build-arg "NODE_IMAGE=${NODE_IMAGE:-node:22-bookworm}"
)
builder="${BUILDER:-default}"

if [[ "${SKIP_TESTS:-0}" != "1" ]]; then
  echo ">> building and running the test stage"
  docker buildx build --builder "$builder" --progress plain "${build_args[@]}" --target test --load \
    -t "${tag}-test" "$ctx"
  docker image rm "${tag}-test" > /dev/null 2>&1 || true
fi

echo ">> building $tag"
tags=(-t "$tag")
for extra in ${EXTRA_TAGS:-}; do
  tags+=(-t "$extra")
done
docker buildx build --builder "$builder" --progress plain "${build_args[@]}" --load "${tags[@]}" "$ctx"
docker image inspect "$tag" --format 'built {{index .RepoTags 0}} {{.Size}} bytes'

if [[ "${PUSH:-0}" == "1" ]]; then
  docker push "$tag"
fi
