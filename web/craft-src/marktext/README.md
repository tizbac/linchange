# MarkText

linchange's Markdown editor wrapper around [Muya](https://github.com/marktext/muya),
the editing core of MarkText, pinned to `@muyajs/core@0.2.0` (MIT).

`web/scripts/fetch-craft.sh` downloads and verifies the npm tarball, copies the
UMD bundle, stylesheet and assets into `craft/marktext/`, and assembles the
files from this directory:

- `index.html` — editor shell and toolbar
- `marktext.css` — layout and light/dark CSS variables
- `marktext.js` — Muya setup, Craft host bridge and `window.marktext` control API
- `marktext-assets.js` — generated at fetch time from the pinned package's icon
  files, because the Muya UMD bundle reads each icon from a named global

The wrapper supports `?host=parent` for the linchange Files host bridge:
`marktext:ready`, `marktext:open`, `marktext:save`, `marktext:dirty` and
`marktext:failed`, plus `window.marktext.execute('file.save', {})`. Without a
host it opens local Markdown files and saves them through the browser.
