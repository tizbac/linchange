#!/bin/sh
# fetch-blender.sh fetches the pinned HeyPuter/blender-wasm release and
# assembles linchange's offline wrapper under <out>/blender/.
#
# Blender is shipped as a separate package (linchange-blender), separate from
# the StoryTold craft package (linchange-craft), because its WebAssembly build
# is much larger and requires cross-origin isolation.
set -eu

OUT="${1:-dist/linchange-web/browser/craft}"
mkdir -p "$OUT"

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
CRAFT_SRC="${CRAFT_SRC:-$SCRIPT_DIR/../craft-src}"

VERSION="1.0.0"
ASSET="blender8-1.tar.gz"
URL="https://github.com/HeyPuter/blender-wasm/releases/download/$VERSION/$ASSET"
# SHA-256 of blender8-1.tar.gz from the pinned 1.0.0 release.
WANT_SHA256="a2ea27d43657450d2fb3309f5e453bf103e35442e0281ccb362b5689555b4d91"

dir="$OUT/blender"
if [ -f "$dir/linchange-bridge.js" ] && [ -f "$dir/blender.wasm.zst" ] &&
   [ -f "$dir/index.html" ] && [ -f "$dir/assets.tar.zst" ]; then
    echo "craft: blender $VERSION already present"
    exit 0
fi

if [ ! -d "$CRAFT_SRC/blender" ]; then
    echo "craft: missing Blender wrapper source at $CRAFT_SRC/blender; refusing" >&2
    exit 1
fi

echo "craft: blender $VERSION ($ASSET)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
curl -fsSL "$URL" -o "$tmp/$ASSET"
got="$(sha256sum "$tmp/$ASSET" | awk '{print $1}')"
if [ "$got" != "$WANT_SHA256" ]; then
    echo "craft: blender SHA-256 mismatch: $got" >&2
    exit 1
fi

mkdir -p "$tmp/unpack"
tar -xzf "$tmp/$ASSET" -C "$tmp/unpack"
src="$tmp/unpack/dist"
if [ ! -d "$src" ]; then
    src="$(find "$tmp/unpack" -maxdepth 2 -type d -name dist | head -1)"
fi
if [ -z "$src" ] || [ ! -f "$src/index.html" ] || [ ! -f "$src/blender.js" ] ||
   [ ! -f "$src/blender.wasm.zst" ] || [ ! -f "$src/assets.tar.zst" ]; then
    echo "craft: blender archive layout is missing dist/index.html or runtime files" >&2
    exit 1
fi

rm -rf "$dir"
mkdir -p "$dir"
cp -a "$src/." "$dir/"
# The splash page is replaced by our offline wrapper: no external fonts,
# analytics or Puter/GitHub links. The huge card image is only for social
# previews and is not needed by the application.
rm -f "$dir"/blender-browser-card-*.png
cp "$CRAFT_SRC/blender/index.html" "$dir/index.html"
cp "$CRAFT_SRC/blender/linchange-bridge.js" "$dir/linchange-bridge.js"
cp "$CRAFT_SRC/blender/LICENSE.txt" "$dir/BLENDER-LICENSE.txt"
rm -rf "$tmp"
echo "craft: blender assembled into $dir"
