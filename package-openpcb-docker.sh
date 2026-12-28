#!/bin/bash
# Build the optional OpenPCB sidecar image entirely inside Docker.
#
# Usage: ./package-openpcb-docker.sh [ref] [--output-dir DIR]
#
# The image holds OpenPCB's web build (frontend + Node backend) with the
# linchange Craft host bridge and the .openpcb project file, pinned to a ref of
# the linchange fork (default: the first bridge release). Run it and point
# linchange's craft.openpcb_url at the service to edit .openpcb files in Files.
# The main linchange package does not depend on it.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_NAME="linchange-openpcb"
DEFAULT_REF="v0.1.1-beta-linchange.1"

die() { echo "error: $*" >&2; exit 1; }

REF="$DEFAULT_REF"
OUTPUT_DIR=""
while [ $# -gt 0 ]; do
    case "$1" in
        --output-dir)
            [ $# -ge 2 ] || die "--output-dir needs a directory"
            OUTPUT_DIR="$2"
            shift 2
            ;;
        -h | --help)
            sed -n '2,12p' "$0"
            exit 0
            ;;
        -*)
            die "unknown option: $1"
            ;;
        *)
            REF="$1"
            shift
            ;;
    esac
done

command -v docker >/dev/null 2>&1 || die "docker is required"

VERSION="$REF"
case "$VERSION" in
    v*) VERSION="${VERSION#v}" ;;
esac

docker build \
    --build-arg "REF=$REF" \
    -t "$PROJECT_NAME:$VERSION" \
    -t "$PROJECT_NAME:latest" \
    -f "$SCRIPT_DIR/Dockerfile.openpcb" \
    "$SCRIPT_DIR" || die "the image build failed"

echo "built $PROJECT_NAME:$VERSION"
if [ -n "$OUTPUT_DIR" ]; then
    mkdir -p "$OUTPUT_DIR"
    docker save "$PROJECT_NAME:$VERSION" | gzip > "$OUTPUT_DIR/$PROJECT_NAME-$VERSION.tar.gz"
    echo "wrote $OUTPUT_DIR/$PROJECT_NAME-$VERSION.tar.gz"
fi