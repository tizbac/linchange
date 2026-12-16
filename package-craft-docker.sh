#!/bin/bash
# Build the optional linchange-craft .deb entirely inside Docker.
#
# Usage: ./package-craft-docker.sh [version] [--output-dir DIR]
#
# The package holds the pinned StoryTold craft web builds (WASM) and installs
# them under /usr/share/linchange/web/craft. The main linchange package does
# not depend on it: installing it is what enables editing drive files in the
# craft apps, and a deployment without it warns instead of serving a 404.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_NAME="linchange-craft"

die() { echo "error: $*" >&2; exit 1; }

git_to_deb_version() {
    local v="$1"
    v="${v#v}"
    v="$(printf '%s' "$v" | sed -e 's/-dirty$/.dirty/' -e 's/-/+g/')"
    case "$v" in
        [0-9]*) ;;
        *) v="0.0.g${v}" ;;
    esac
    printf '%s' "$v"
}

detect_arch() {
    if command -v dpkg >/dev/null 2>&1; then
        dpkg --print-architecture
        return
    fi
    local machine
    machine="$(docker info --format '{{.Architecture}}' 2>/dev/null || true)"
    [ -n "${machine}" ] || machine="$(uname -m)"
    case "${machine}" in
        x86_64) echo amd64 ;;
        aarch64) echo arm64 ;;
        armv7l) echo armhf ;;
        i386|i686) echo i386 ;;
        *) echo "${machine}" ;;
    esac
}

VERSION=""
OUTPUT_DIR=""
while [ $# -gt 0 ]; do
    case "$1" in
        --output-dir)
            [ $# -ge 2 ] || die "--output-dir needs a directory"
            OUTPUT_DIR="$2"; shift 2 ;;
        --output-dir=*)
            OUTPUT_DIR="${1#--output-dir=}"; shift ;;
        -*)
            die "unknown option: $1" ;;
        *)
            [ -z "${VERSION}" ] || die "unexpected argument: $1"
            VERSION="$1"; shift ;;
    esac
done

if [ -z "${VERSION}" ]; then
    GIT_VERSION="$(git -C "${SCRIPT_DIR}" describe --tags --always --dirty 2>/dev/null || echo dev)"
    VERSION="$(git_to_deb_version "${GIT_VERSION}")"
fi
OUTPUT_DIR="${OUTPUT_DIR:-${SCRIPT_DIR}/dist}"
ARCH="$(detect_arch)"
OUTPUT_DEB="${OUTPUT_DIR}/${PROJECT_NAME}_${VERSION}_${ARCH}.deb"

mkdir -p "${OUTPUT_DIR}"
OUTPUT_DIR="$(cd "${OUTPUT_DIR}" && pwd)"
BUILD_TAG="${VERSION//+/_}"

echo "Building ${PROJECT_NAME}_${VERSION}_${ARCH}.deb using Docker"
docker build \
    --build-arg VERSION="${VERSION}" \
    --build-arg ARCH="${ARCH}" \
    -f "${SCRIPT_DIR}/Dockerfile.craft" \
    -t "${PROJECT_NAME}-builder:${BUILD_TAG}" \
    "${SCRIPT_DIR}"

docker run --rm \
    --user "$(id -u):$(id -g)" \
    -v "${OUTPUT_DIR}:/output" \
    "${PROJECT_NAME}-builder:${BUILD_TAG}" \
    cp /package.deb "/output/${PROJECT_NAME}_${VERSION}_${ARCH}.deb"

[ -f "${OUTPUT_DEB}" ] || die "the container did not produce ${OUTPUT_DEB}"
echo "Package created: ${OUTPUT_DEB} ($(du -h "${OUTPUT_DEB}" | cut -f1))"
echo "Install with: sudo dpkg -i ${OUTPUT_DEB}"
