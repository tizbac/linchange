# Craft apps: can they be multi-user like Google Drive?

Short answer: no — not with the craft apps as they are, and not by anything
linchange can add on its own side. The user's instinct is right. This note
records why, what Google-Drive-style editing would actually take, and the
realistic options.

## How the craft apps work today

The craft editors (FigCraft, DeckCraft, GridCraft, WordCraft, CadCraft,
PhotoCraft, VectorCraft, FilmCraft, LightCraft, EffectCraft, DesignCraft,
TextureCraft, MaterialCraft, SoundCraft, Craft-Anything, SolidCraft, SCADCraft,
MathCraft, ElectCraft, LaTeXCraft, FieldCraft, CamCraft, LayoutCraft and
CADCraft) are not linchange code. They are third-party WebAssembly builds — Rust/eframe (egui)
applications — fetched as pinned, checksum-verified release archives by
`web/scripts/fetch-craft.sh` and served statically at `/craft/<app>/`
(`Dockerfile.craft`, the optional `linchange-craft` package). MarkText is a
linchange-owned DOM wrapper around the pinned `@muyajs/core` Muya editor,
assembled into the same package and served at `/craft/marktext/`. Blender is
the pinned HeyPuter/blender-wasm WebAssembly build with linchange's offline
host bridge (`web/craft-src/blender`, `web/scripts/fetch-blender.sh`), shipped
separately as the optional `linchange-blender` package and served at
`/craft/blender/` with cross-origin isolation headers.

The drive embeds each one in an iframe and talks to it through a small
postMessage protocol (`web/src/app/files/files.component.ts`):

| Direction | Message | Payload |
| --- | --- | --- |
| host → app | `<app>:open` | the whole file's bytes (a transferable `ArrayBuffer`) |
| app → host | `<app>:ready` | nothing |
| app → host | `<app>:dirty` | a boolean |
| app → host | `<app>:save` | the whole file's bytes, plus name/saveAs |
| app → host | `<app>:download` | a Blob (SolidCraft's save path) |

That is the entire contract: **bytes in, bytes out, one document per iframe.**
There is no session, no incremental operation stream, no presence, no awareness
of other viewers. The app owns its document entirely in memory; the host owns
the stored bytes. The mail reader uses the same shape for attachment copies.

OpenPCB is the exception. It is not a static build but a Node + SQLite service,
so it runs as a sidecar (`craft.openpcb_url`) and linchange embeds its web UI
from the sidecar's own origin. The linchange fork of OpenPCB adds the Craft host
bridge and a `.openpcb` project file — a snapshot of one design — so Files can
open and save board files like any other craft document. The sidecar keeps one
workspace database per deployment and has no user model of its own; isolation
between users is what linchange's drive permissions provide.

## What Google-Drive-style co-editing requires

Live multi-user editing is not a storage feature; it is an editor feature. It
needs, at minimum:

1. **A shared document model.** Every client applies the same edits to the same
   model, and concurrent edits merge deterministically. That means a CRDT
   (Yjs, Automerge) or an operational-transform engine inside each editor.
2. **A real-time sync server.** A process that receives operations, fans them
   out to the other clients, orders them, and reconnects clients that dropped.
3. **Presence/awareness.** Cursors, selections, "who is here" — so editors can
   show each other working.
4. **Editors built on the shared model.** The document the user manipulates
   must *be* the CRDT/OT state, not a private in-memory tree that is exported
   as a file at save time.

Point 4 is the blocker. None of the craft apps is built that way, and they are
compiled binaries linchange does not control.

## Why the craft apps cannot do it as-is

- **They are whole-file binaries.** An eframe/egui app holds its document in
  native memory and exposes only load-bytes/save-bytes. There is no hook for
  "apply this remote operation" because the app was never written to receive
  one. Adding it means changing the editor's core, upstream.
- **They are pinned third-party releases.** `fetch-craft.sh` verifies release
  checksums so builds are reproducible. linchange cannot patch a WASM binary to
  speak a collaboration protocol; only StoryTold (and tangency-labs, for
  SolidCraft) could ship such a build.
- **The host bridge is whole-file by design.** `:open`/`:save` move complete
  documents. Extending the protocol to stream operations would require the app
  side to understand operations — the same upstream problem.
- **The storage model is whole-blob.** Files are content-addressed blobs with
  version history (`drive_file_versions`); a save replaces the bytes. There is
  no operation log to replay or merge. (The chat hub's WebSocket exists, but it
  carries chat and meeting signalling, not document state.)

## What linchange does instead — and why that is the honest model

The conflict-safe save work (revision-checked `PUT` with `If-Match`, the
conflict dialog, and the silent refresh of clean editors) is the correct
behaviour for standalone whole-file editors:

- Two people editing the same file no longer silently overwrite each other; the
  second save is refused and the user chooses save-as, overwrite, or discard.
- A clean editor polls the stored revision and refreshes silently, so most
  conflicts never happen.

This is, effectively, what Google Docs itself degrades to when clients are
offline or not collaborating: last-writer-wins with an explicit merge choice.
For files that are *documents owned by one person*, it is arguably better than
silent merging, because it never fabricates a merged result nobody chose.

## Realistic options, ranked

1. **Keep the current model (recommended).** Whole-file saves + conditional
   writes + conflict dialog + silent refresh. Honest, already shipped, and it
   matches what the editors can actually express.
2. **Ask upstream for a collaboration build.** If true co-editing is wanted, the
   only path is the craft authors shipping a CRDT-based web build plus a sync
   server (or an API for one). linchange could then host it and adapt the
   bridge. This is outside linchange's control and should not be planned around.
3. **Advisory locks ("in use by …").** A weaker, feasible middle ground: show
   who has a file open and warn or refuse a second editor. This *prevents*
   conflicts by allowing one editor at a time; it does not create co-editing.
   It would need a presence channel (the chat hub could carry it) and a lock
   concept the storage layer does not have today.
4. **Native collaborative editors.** Replace the craft apps with linchange-owned
   editors built on Yjs + a sync server. Enormous effort, and it trades fifteen
   specialised editors for however many linchange builds. Not justified while
   the craft apps exist.

## Conclusion

Google-Drive-style multi-user editing would require the editors themselves to
speak a shared-model protocol. The craft apps are closed, pinned, whole-file
WASM binaries that only ever exchange complete documents, so no server-side
change in linchange can make them collaborate. The shipped conflict detection
and silent refresh are the right answer for this architecture; if live
co-editing ever becomes a requirement, it has to come from the craft authors or
from replacing the editors — not from linchange bolting sync onto iframes.