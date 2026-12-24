#!/bin/sh
# fetch-craft.sh fetches the pinned craft web builds (WASM) and unpacks
# them under the output directory as:
#
#   <out>/<app>/... for every web build listed at the bottom.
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
        # Verify only the downloaded asset: newer releases list SHA256SUMS.txt
        # itself in the manifest, which can never match its own contents.
        (cd "$tmp" && printf '%s\n' "$line" | sha256sum -c - >/dev/null)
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
    # PhotoCraft's boot glue resolves its eframe snippet through app/, while
    # the release puts snippets at the site root. Keep both working.
    if [ -d "$dir/snippets" ] && [ -d "$dir/app" ] && [ ! -d "$dir/app/snippets" ]; then
        cp -a "$dir/snippets" "$dir/app/snippets"
    fi
    rm -rf "$tmp"
    echo "craft: $app unpacked into $dir"
}

fetch wordcraft storytold/wordcraft \
    v0.21.0 wordcraft-web-0.21.0.zip
fetch gridcraft storytold/gridcraft \
    v0.20.0 gridcraft-web-0.20.0.zip
fetch deckcraft storytold/deckcraft \
    v0.20.0 deckcraft-web-0.20.0.zip
fetch pdfcraft storytold/pdfcraft \
    v0.23.2 pdfcraft-web-0.23.2.zip
fetch photocraft storytold/photocraft \
    v0.24.6 photocraft-web-0.24.6.zip
fetch vectorcraft storytold/vectorcraft \
    v0.26.0 vectorcraft-web-0.26.0.zip
fetch filmcraft storytold/filmcraft \
    v0.21.1 filmcraft-web-0.21.1.zip
fetch lightcraft storytold/lightcraft \
    v0.23.0 lightcraft-web-0.23.0.zip
fetch effectcraft storytold/effectcraft \
    v0.26.0 effectcraft-web-0.26.0.zip
fetch designcraft storytold/designcraft \
    v0.22.0 designcraft-web-0.22.0.zip
fetch figcraft storytold/figcraft \
    v0.21.0 figcraft-web-0.21.0.zip
fetch texturecraft storytold/texturecraft \
    v0.7.3 texturecraft-web-0.7.3.zip
fetch materialcraft storytold/materialcraft \
    v0.5.0 materialcraft-web-0.5.0.zip
fetch soundcraft storytold/soundcraft \
    v0.21.0 soundcraft-web-0.21.0.zip
fetch craft-anything storytold/craft-anything \
    v0.7.0 craft-anything-web-0.7.0.zip
fetch scadcraft tizbac/scadcraft \
    v0.1.0 scadcraft-web-0.1.0.zip
fetch mathcraft tizbac/mathcraft \
    v0.2.9 mathcraft-web-0.2.9.zip
fetch electcraft tizbac/electcraft \
    v0.1.0 electcraft-web-0.1.0.zip
fetch latexcraft tizbac/latexcraft \
    v0.2.0 latexcraft-web-0.2.0.zip
fetch fieldcraft tizbac/fieldcraft \
    v0.11.0-linchange.1 fieldcraft-web-0.11.0.zip
fetch camcraft tizbac/Camcraft \
    v0.23.0-linchange.1 camcraft-web-0.23.0.zip
fetch cadcraft tizbac/cadcraft \
    v0.22.1-linchange.1 cadcraft-web-0.22.1.zip
fetch solidcraft tangency-labs/solidcraft \
    v0.66.0 solidcraft-web-0.66.0.zip
