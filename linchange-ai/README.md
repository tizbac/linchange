# linchange-ai

The AI embeddings service for linchange, as two Debian packages built by
`package-linchange-ai.sh`:

1. **The llama.cpp backport** — `llama.cpp-tools` (the server), `libllama1`,
   `libggml1` and their kin. llama.cpp is not in Debian trixie; it is in sid.
   These packages are the sid source packages — the very ones Debian ships —
   rebuilt against trixie, CPU-only. They are ordinary Debian packages: the
   server lives at `/usr/bin/llama-server`, the libraries where Debian puts
   them.

2. **linchange-ai** — the embeddinggemma model (text and multimodal
   projector, Q8_0 from the official GGUF repository), the systemd unit and
   the service account. It carries no binaries: it depends on the backported
   `llama.cpp-tools`.

## Build

```sh
./linchange-ai/package-linchange-ai.sh
```

The first build compiles llama.cpp inside Docker (trixie); later builds are
cached as long as the pinned sid versions do not change. The models are
downloaded once into `models/` and cached there. `NO_CACHE=1` forces a full
rebuild. The artifacts land in `dist/`.

## Install

```sh
sudo dpkg -i dist/libggml1_*.deb dist/libllama1_*.deb \
             dist/llama.cpp-tools_*.deb dist/linchange-ai_*.deb
```

(the backport first — `linchange-ai` depends on it; `apt install ./dist/*.deb`
resolves the order on its own).

## Use

Point linchange's configuration at the service and the AI search index starts
filling:

```yaml
ai:
  embeddings: builtin
```

The unit serves the embeddings endpoint on `127.0.0.1:8191` — the address
linchange's builtin mode answers on — under its own systemd account, with a
restart on crash. The index lives in linchange's database and resumes where
it left off across restarts.

## Why a separate package

The server is upstream software with its own release cycle; linchange-ai is
the model and the unit that make it linchange's embeddings service. Keeping
them apart means the backport can be rebuilt when sid moves, without touching
the model, and a deployment that runs its own llama.cpp can drop the backport
and point `ai.embeddings` at its URL instead.