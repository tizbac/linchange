#!/bin/bash
# Build the linchange appliance ISO.
#
# The ISO is a Debian live image with:
#   * the linchange .deb pre-installed;
#   * Calamares for installing Debian + the appliance to disk;
#   * a first-boot service that reuses `linchange setup` on tty1;
#   * a linchange GRUB theme on the ISO and on the installed system.
#
# Everything runs inside a privileged Debian container because live-build
# needs chroot/mount. The host needs only Docker (or root + the packages in
# Dockerfile.builder).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/.." && pwd)"
OUT="$HERE/out"
BUILDER_IMAGE="${BUILDER_IMAGE:-linchange-appliance-builder:trixie}"

usage() {
    cat <<EOF
Usage: ${0##*/} [options]

  --deb PATH        use this linchange .deb (default: newest ../dist/linchange_*.deb,
                    or build one with ../package-docker.sh)
  --version VERSION package version label (default: from the .deb)
  --no-cache        force a fresh builder image
  -h, --help        this help

Output: appliance/out/linchange-appliance_<version>_amd64.iso
EOF
}

DEB="${DEB:-}"
VERSION="${VERSION:-}"
NO_CACHE=0
while [ $# -gt 0 ]; do
    case "$1" in
        --deb) DEB="${2:?--deb needs a path}"; shift 2 ;;
        --version) VERSION="${2:?--version needs a value}"; shift 2 ;;
        --no-cache) NO_CACHE=1; shift ;;
        --inside) shift ;;
        -h|--help) usage; exit 0 ;;
        *) echo "unknown argument: $1" >&2; usage >&2; exit 2 ;;
    esac
done

# ---- inside the builder container -----------------------------------------
if [ "${1:-}" = "--inside" ] || [ "${LINCHANGE_APPLIANCE_INSIDE:-0}" = "1" ]; then
    export DEBIAN_FRONTEND=noninteractive
    export LC_ALL=C

    cd "$HERE"

    # Never run live-build in the source config tree: lb config writes generated
    # files (and root-owned symlinks) next to the user's configuration. Work in
    # a disposable copy instead, then add the custom hooks after lb config has
    # populated config/hooks/normal.
    WORK="$HERE/work"
    rm -rf "$WORK"
    mkdir -p "$WORK"
    cp -a "$HERE/config/." "$WORK/config/"

    cd "$WORK"
    lb config \
        --distribution trixie \
        --architecture amd64 \
        --binary-images iso-hybrid \
        --bootloaders "grub-efi grub-pc" \
        --debian-installer none \
        --archive-areas "main contrib non-free-firmware" \
        --apt-recommends true \
        --memtest none \
        --iso-application "linchange appliance" \
        --iso-publisher "linchange" \
        --iso-volume "LINCHANGE_APPLIANCE" \
        --bootappend-live "boot=live components quiet" \
        --mirror-bootstrap "http://deb.debian.org/debian" \
        --mirror-chroot "http://deb.debian.org/debian" \
        --mirror-binary "http://deb.debian.org/debian"

    mkdir -p config/hooks/normal
    cp "$HERE"/hooks/*.hook.chroot config/hooks/normal/
    chmod 0755 config/hooks/normal/*.hook.chroot

    lb build

    mkdir -p "$OUT"
    iso="$(ls -1t live-image-*.hybrid.iso live-image-*.iso 2>/dev/null | head -1)"
    [ -n "$iso" ] || { echo "live-build produced no ISO" >&2; exit 1; }
    dest="$OUT/linchange-appliance_${VERSION}_amd64.iso"
    cp "$iso" "$dest"
    ( cd "$OUT" && sha256sum "$(basename "$dest")" > "$(basename "$dest").sha256" )
    # The builder runs as root; hand the artifacts back to the caller and
    # remove the multi-gigabyte work tree unless KEEP_WORK asks for it.
    if [ -n "${HOST_UID:-}" ] && [ -n "${HOST_GID:-}" ]; then
        chown "$HOST_UID:$HOST_GID" "$dest" "$dest.sha256"
    fi
    [ "${KEEP_WORK:-0}" = "1" ] || rm -rf "$WORK"
    echo "ISO: $dest"
    exit 0
fi

# ---- host side: choose the package and start the builder -------------------
if [ -z "$DEB" ]; then
    DEB="$(ls -1t "$REPO"/dist/linchange_*.deb 2>/dev/null | head -1 || true)"
fi
if [ -z "$DEB" ]; then
    echo "No .deb in ../dist; building one with package-docker.sh"
    ( cd "$REPO" && ./package-docker.sh )
    DEB="$(ls -1t "$REPO"/dist/linchange_*.deb | head -1)"
fi
[ -f "$DEB" ] || { echo "no such .deb: $DEB" >&2; exit 1; }
DEB="$(cd "$(dirname "$DEB")" && pwd)/$(basename "$DEB")"

if [ -z "$VERSION" ]; then
    VERSION="$(basename "$DEB")"
    VERSION="${VERSION#linchange_}"
    VERSION="${VERSION%_amd64.deb}"
fi
# A filename-safe ISO version. The .deb keeps the original.
ISO_VERSION="$(printf '%s' "$VERSION" | sed 's/[^A-Za-z0-9._-]/_/g')"

rm -f "$HERE"/config/packages.chroot/*.deb
cp "$DEB" "$HERE/config/packages.chroot/$(basename "$DEB")"

mkdir -p "$OUT"

if [ "$(id -u)" -eq 0 ]; then
    VERSION="$ISO_VERSION" LINCHANGE_APPLIANCE_INSIDE=1 exec "$HERE/build.sh" --inside
fi

command -v docker >/dev/null 2>&1 || {
    echo "Docker is required (or run this script as root with the packages in Dockerfile.builder)" >&2
    exit 1
}

if [ "$NO_CACHE" -eq 1 ] || ! docker image inspect "$BUILDER_IMAGE" >/dev/null 2>&1; then
    echo "Building the appliance builder image..."
    cache_args=()
    [ "$NO_CACHE" -eq 1 ] && cache_args=(--no-cache)
    docker build "${cache_args[@]}" -f "$HERE/Dockerfile.builder" -t "$BUILDER_IMAGE" "$HERE"
fi

echo "Running live-build in the privileged builder container..."
docker run --privileged --rm \
    -e VERSION="$ISO_VERSION" \
    -e LINCHANGE_APPLIANCE_INSIDE=1 \
    -e HOST_UID="$(id -u)" \
    -e HOST_GID="$(id -g)" \
    -e KEEP_WORK="${KEEP_WORK:-0}" \
    -v "$REPO:/src" \
    -w /src/appliance \
    -v "$OUT:/out" \
    "$BUILDER_IMAGE" \
    /src/appliance/build.sh --inside

echo
echo "Done."
ls -lh "$OUT"/linchange-appliance_*.iso 2>/dev/null || true
