#!/bin/sh
# fetch-craft.sh fetches the pinned StoryTold craft web builds (WASM) and
# unpacks them under the output directory as:
#
#   <out>/wordcraft/...  <out>/gridcraft/...  <out>/cadcraft/...  <out>/solidcraft/...
#
# They are served by linchange at /craft/<app>/ and embedded by the files
# editor. The versions are pinned and their release checksums are verified, so
# a package build is reproducible and does not run whatever is latest.
set -eu

OUT="${1:-dist/linchange-web/browser/craft}"
mkdir -p "$OUT"

fetch() {
    app="$1" repo="$2" tag="$3" asset="$4"
    echo "craft: $app $tag ($asset)"
    base="https://github.com/$repo/releases/download/$tag"
    dir="$OUT/$app"
    if [ -f "$dir/index.html" ]; then
        echo "craft: $app already present"
        return
    fi
    tmp="$(mktemp -d)"
    trap 'rm -rf "$tmp"' EXIT
    curl -fsSL "$base/SHA256SUMS.txt" -o "$tmp/SHA256SUMS.txt"
    curl -fsSL "$base/$asset" -o "$tmp/$asset"
    line="$(grep "  $asset\$" "$tmp/SHA256SUMS.txt" || true)"
    if [ -n "$line" ]; then
        (cd "$tmp" && sha256sum -c SHA256SUMS.txt --ignore-missing >/dev/null)
    else
        echo "craft: no checksum entry for $asset; refusing" >&2
        exit 1
    fi
    unzip -q "$tmp/$asset" -d "$tmp/unpack"
    src="$(find "$tmp/unpack" -maxdepth 1 -mindepth 1 -type d | head -1)"
    if [ -z "$src" ]; then
        # Some archives have the files at the top level.
        src="$tmp/unpack"
    fi
    rm -rf "$dir"
    mkdir -p "$dir"
    cp -a "$src/." "$dir/"
    rm -rf "$tmp"
    echo "craft: $app unpacked into $dir"
}

fetch wordcraft storytold/wordcraft \
    v0.21.0 wordcraft-web-0.21.0.zip
fetch gridcraft storytold/gridcraft \
    v0.20.0 gridcraft-web-0.20.0.zip
fetch cadcraft storytold/cadcraft \
    v0.21.0 cadcraft-web-0.21.0.zip
fetch solidcraft tangency-labs/solidcraft \
    v0.66.0 solidcraft-web-0.66.0.zip
