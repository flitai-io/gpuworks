#!/bin/sh
# Install Debian packages in CI with IPv4-only, non-pipelined HTTP, bounded
# timeouts, optional archive caching, and automatic mirror fallback.
#
# Usage:
#   sh scripts/ci_apt_install.sh [--cache-dir DIR] [--download-only] \
#     [--timeout SEC] [--update-timeout SEC] [--install-timeout SEC] \
#     -- pkg1 [pkg2 ...]
set -eu

cache_dir=""
download_only=0
req_timeout=15
update_timeout=60
install_timeout=240

while [ "$#" -gt 0 ]; do
  case "$1" in
    --cache-dir)
      cache_dir=$2
      shift 2
      ;;
    --download-only)
      download_only=1
      shift
      ;;
    --timeout)
      req_timeout=$2
      shift 2
      ;;
    --update-timeout)
      update_timeout=$2
      shift 2
      ;;
    --install-timeout)
      install_timeout=$2
      shift 2
      ;;
    --)
      shift
      break
      ;;
    *)
      echo "ci_apt_install: unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if [ "$#" -eq 0 ]; then
  echo "ci_apt_install: at least one package is required" >&2
  exit 2
fi

sources_file=${CI_APT_SOURCES:-/etc/apt/sources.list.d/debian.sources}
apt_bin=${CI_APT_GET:-apt-get}
docker_clean=${CI_APT_DOCKER_CLEAN:-/etc/apt/apt.conf.d/docker-clean}
default_mirrors="mirrors.tuna.tsinghua.edu.cn mirrors.ustc.edu.cn mirrors.aliyun.com deb.debian.org"
mirrors=${DEBIAN_MIRRORS:-$default_mirrors}
if [ -n "${DEBIAN_MIRROR:-}" ]; then
  mirrors="$DEBIAN_MIRROR $mirrors"
fi

if [ -n "$cache_dir" ]; then
  mkdir -p "$cache_dir/partial"
  rm -f "$docker_clean"
fi

orig_sources=""
cleanup() {
  if [ -n "$orig_sources" ] && [ -f "$orig_sources" ]; then
    rm -f "$orig_sources"
  fi
}
trap cleanup EXIT

if [ -f "$sources_file" ]; then
  orig_sources=$(mktemp)
  cp "$sources_file" "$orig_sources"
fi

run_bounded() {
  limit=$1
  shift
  if command -v timeout >/dev/null 2>&1; then
    timeout "$limit" "$@"
  else
    "$@"
  fi
}

run_install() {
  if [ -n "$cache_dir" ] && [ "$download_only" -eq 1 ]; then
    run_bounded "$install_timeout" "$apt_bin" -qq \
      -o Acquire::ForceIPv4=true \
      -o Acquire::http::Pipeline-Depth=0 \
      -o "Acquire::http::Timeout=$req_timeout" \
      -o Acquire::Retries=1 \
      -o "Dir::Cache::Archives=$cache_dir" \
      install -y --download-only --no-install-recommends "$@"
  elif [ -n "$cache_dir" ]; then
    run_bounded "$install_timeout" "$apt_bin" -qq \
      -o Acquire::ForceIPv4=true \
      -o Acquire::http::Pipeline-Depth=0 \
      -o "Acquire::http::Timeout=$req_timeout" \
      -o Acquire::Retries=1 \
      -o "Dir::Cache::Archives=$cache_dir" \
      install -y --no-install-recommends "$@"
  elif [ "$download_only" -eq 1 ]; then
    run_bounded "$install_timeout" "$apt_bin" -qq \
      -o Acquire::ForceIPv4=true \
      -o Acquire::http::Pipeline-Depth=0 \
      -o "Acquire::http::Timeout=$req_timeout" \
      -o Acquire::Retries=1 \
      install -y --download-only --no-install-recommends "$@"
  else
    run_bounded "$install_timeout" "$apt_bin" -qq \
      -o Acquire::ForceIPv4=true \
      -o Acquire::http::Pipeline-Depth=0 \
      -o "Acquire::http::Timeout=$req_timeout" \
      -o Acquire::Retries=1 \
      install -y --no-install-recommends "$@"
  fi
}

tried=""
for mirror in $mirrors; do
  case " $tried " in
    *" $mirror "*) continue ;;
  esac
  tried="$tried $mirror"

  if [ -n "$orig_sources" ]; then
    sed -e "s|https\?://deb\.debian\.org|http://$mirror|g" \
        -e "s|https\?://security\.debian\.org|http://$mirror|g" \
        "$orig_sources" > "$sources_file"
  fi

  echo "ci_apt_install: trying mirror $mirror" >&2

  if ! run_bounded "$update_timeout" "$apt_bin" -qq \
    -o Acquire::ForceIPv4=true \
    -o Acquire::http::Pipeline-Depth=0 \
    -o "Acquire::http::Timeout=$req_timeout" \
    -o Acquire::Retries=1 \
    update; then
    echo "ci_apt_install: apt-get update failed on $mirror; trying next mirror" >&2
    continue
  fi

  if run_install "$@"; then
    exit 0
  fi

  echo "ci_apt_install: apt-get install failed on $mirror; trying next mirror" >&2
done

echo "ci_apt_install: all mirrors failed ($tried)" >&2
exit 1
