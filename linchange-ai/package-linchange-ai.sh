#!/bin/bash
# linchange-ai Docker-based package builder
#
# Usage: ./package-linchange-ai.sh [version] [--output-dir DIR]
#
# Two artifacts come out of Docker, into the output directory (dist/ by
# default):
#
#   the llama.cpp stack backported to trixie — llama.cpp-tools (the server),
#   libllama1, libggml1 and their kin — built from the Debian sid source
#   packages, the way Debian ships them;
#
#   linchange-ai itself: the embeddinggemma model, the systemd unit and the
#   service account, depending on the backported server. It carries no
#   binaries.
#
# The host needs only Docker and this script. The models are downloaded once
# into linchange-ai/models/ and cached there; the backport build is cached by
# Docker as long as the pinned sid versions do not change.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

usage() {
    cat <<EOF
Usage: ${0##*/} [version] [--output-dir DIR]

Build the linchange-ai package and the llama.cpp backport it depends on.

Positional:
  version                  Package version (default: derived from git describe)

Options:
  --output-dir DIR         Where to put the .deb files (default: ../dist)
  -h, --help               Show this help

Environment:
  NO_CACHE=1               Disable Docker layer caching (a full llama.cpp
                           rebuild, from scratch)
EOF
}

die() {
    echo "error: $*" >&2
    exit 1
}

# git_to_deb_version turns git describe output into a version Debian accepts,
# the way package-docker.sh does: '~' would sort before the tag, so the
# describe separators are mapped onto '+' and '.' instead.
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
    local machine
    if command -v dpkg >/dev/null 2>&1; then
        dpkg --print-architecture
        return
    fi
    machine="$(docker info --format '{{.Architecture}}' 2>/dev/null || true)"
    [ -n "${machine}" ] || machine="$(uname -m)"
    case "${machine}" in
        x86_64)   echo amd64 ;;
        aarch64)  echo arm64 ;;
        armv7l)   echo armhf ;;
        i386|i686) echo i386 ;;
        *)        echo "${machine}" ;;
    esac
}

VERSION=""
OUTPUT_DIR=""

while [ $# -gt 0 ]; do
    case "$1" in
        -h|--help)
            usage
            exit 0
            ;;
        --output-dir)
            [ $# -ge 2 ] || die "--output-dir needs a directory"
            OUTPUT_DIR="$2"
            shift 2
            ;;
        --output-dir=*)
            OUTPUT_DIR="${1#--output-dir=}"
            shift
            ;;
        -*)
            die "unknown option: $1 (try --help)"
            ;;
        *)
            [ -z "${VERSION}" ] || die "unexpected argument: $1 (version is already '${VERSION}')"
            VERSION="$1"
            shift
            ;;
    esac
done

if [ -z "${VERSION}" ]; then
    GIT_VERSION="$(git -C "${REPO_DIR}" describe --tags --always --dirty 2>/dev/null || echo 'dev')"
    VERSION="$(git_to_deb_version "${GIT_VERSION}")"
fi
OUTPUT_DIR="${OUTPUT_DIR:-${REPO_DIR}/dist}"
ARCH="$(detect_arch)"

# The models, cached in linchange-ai/models/: the embedding model and its
# multimodal projector, both from the official GGUF repository. A partial
# download (the .tmp left behind) is re-fetched, never kept.
HF_BASE="https://huggingface.co/ggml-org/embeddinggemma-2-GGUF/resolve/main"
MODELS="embeddinggemma-2-Q8_0.gguf mmproj-embeddinggemma-2-Q8_0.gguf"

mkdir -p "${SCRIPT_DIR}/models"
for model in ${MODELS}; do
    if [ ! -s "${SCRIPT_DIR}/models/${model}" ]; then
        echo "Downloading ${model} ..."
        curl -fSL --retry 3 -o "${SCRIPT_DIR}/models/${model}.tmp" "${HF_BASE}/${model}" \
            || die "could not download ${model} from ${HF_BASE}"
        mv "${SCRIPT_DIR}/models/${model}.tmp" "${SCRIPT_DIR}/models/${model}"
    fi
done

NO_CACHE_FLAG=()
[ -n "${NO_CACHE:-}" ] && NO_CACHE_FLAG=(--no-cache)

mkdir -p "${OUTPUT_DIR}"
OUTPUT_DIR="$(cd "${OUTPUT_DIR}" && pwd)"

echo "Building linchange-ai_${VERSION}_${ARCH}.deb and the llama.cpp backport using Docker"

BUILD_TAG="linchange-ai-builder:${VERSION//+/_}"

echo "Building Docker build image (the first build compiles llama.cpp; later ones are cached)..."
docker build \
    "${NO_CACHE_FLAG[@]+"${NO_CACHE_FLAG[@]}"}" \
    --target packager \
    --build-arg VERSION="${VERSION}" \
    --build-arg ARCH="${ARCH}" \
    -f "${SCRIPT_DIR}/Dockerfile" \
    -t "${BUILD_TAG}" \
    "${SCRIPT_DIR}"

echo "Copying the packages out..."
# The copy runs as the invoking user so the artifacts left in the output
# directory are not owned by root.
docker run --rm \
    --user "$(id -u):$(id -g)" \
    -e OUT_NAME="linchange-ai_${VERSION}_${ARCH}.deb" \
    -v "${OUTPUT_DIR}:/output" \
    "${BUILD_TAG}" \
    sh -c 'cp /package.deb "/output/${OUT_NAME}" && cp /backport/*.deb /output/'

OUTPUT_DEB="${OUTPUT_DIR}/linchange-ai_${VERSION}_${ARCH}.deb"
[ -f "${OUTPUT_DEB}" ] || die "the container did not produce ${OUTPUT_DEB}"

echo ""
echo "Packages created in ${OUTPUT_DIR}:"
ls -lh "${OUTPUT_DIR}"/linchange-ai_*.deb "${OUTPUT_DIR}"/llama.cpp-tools_*.deb 2>/dev/null | awk '{print "  " $9 " (" $5 ")"}'
echo ""
echo "Install with (backport first — linchange-ai depends on it):"
echo "  sudo dpkg -i ${OUTPUT_DIR}/libggml1_*.deb ${OUTPUT_DIR}/libllama1_*.deb \\"
echo "               ${OUTPUT_DIR}/llama.cpp-tools_*.deb ${OUTPUT_DEB}"
echo "Then point linchange's config at the service:"
echo "  ai:"
echo "    embeddings: builtin"