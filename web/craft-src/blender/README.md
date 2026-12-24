# Blender for linchange Files

This directory holds linchange's offline wrapper around the pinned
[HeyPuter/blender-wasm](https://github.com/HeyPuter/blender-wasm) release
`1.0.0` (`blender8-1.tar.gz`, upstream GPL-2.0-or-later; see `LICENSE.txt`).

`web/scripts/fetch-blender.sh` downloads and verifies the release tarball,
unpacks its `dist/` directory into `craft/blender/`, removes the upstream
demo page, and installs:

- `index.html` — the launch/splash page without external fonts, analytics or
  Puter links, loading only local assets plus the bridge script.
- `linchange-bridge.js` — the Craft host bridge and WasmFS provider. It opens
  a `.blend` from the drive, mounts the document and sibling folder files via
  linchange's read-only WebDAV capability, routes Blender saves back through
  the host, and exposes `window.blender.execute('file.save', {})`.

Blender's WebAssembly runtime uses pthreads and WebGPU, so the server sends
`Cross-Origin-Opener-Policy: same-origin` and
`Cross-Origin-Embedder-Policy: require-corp` on `/craft/blender/` and on the
SPA shell that frames it.
