# Embedded Emoji Font Directory

This tracked placeholder ensures `//go:embed fonts` compiles cleanly on fresh clones.

Downloaded `.ttf` files in this directory are **ignored by Git** (see root `.gitignore`) and fetched at build/CI time:

- **Font**: `TwemojiMozilla.ttf` (`mozilla/twemoji-colr` `v0.7.0`, COLR v0 + CPAL v0)
- **Source**: `https://github.com/mozilla/twemoji-colr/releases/download/v0.7.0/Twemoji.Mozilla.ttf`
- **SHA256**: `6d90152ee0d29e82fe2a87793af5aa4b7ad13e6538360889e141e81ed299ee8e`
- **Size**: `1,474,284` bytes
- **License**: Apache License 2.0 (builder/font tooling) and CC-BY 4.0 (Twemoji artwork by Twitter/X & contributors)

## Local Fetch

```bash
go run ./cmd/genassets -fonts-only
```

Optionally pass a GitHub mirror URL prefix if needed:

```bash
go run ./cmd/genassets -fonts-only -mirror https://gh-proxy.example
```

When `TwemojiMozilla.ttf` is absent locally, Windows/Linux builds still succeed and fall back gracefully to system fonts. On macOS (`darwin`), the font is never embedded because `Apple Color Emoji` natively supports all country flags.
