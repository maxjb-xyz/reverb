<p align="center">
  <img src="web/public/wordmark.png" alt="Reverb." width="240" />
</p>

<h1 align="center">Reverb</h1>
<p align="center">
  Self-hosted music, done right. Search, download, play. All in app.<br/>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00798A?logo=go&logoColor=white" />
  <img src="https://img.shields.io/badge/React-19-149ECA?logo=react&logoColor=white" />
  <img src="https://img.shields.io/badge/Docker-ready-0B5EA8?logo=docker&logoColor=white" />
  <img src="https://img.shields.io/badge/license-AGPL_v3-A00000" />
</p>

**Reverb** is a self-hosted music app that unifies your existing music library, the
broader catalog you can search online, and one-click downloading — in a single
fast web UI. It is a Go single-binary modular monolith with an embedded
React/TypeScript SPA.

> Reverb is for personal use with music you have the legal right to download. See
> [Legal & ethical use](#legal--ethical-use).

## Screenshots

![Search Everywhere](docs/screenshots/search-everywhere.png)
_Search Everywhere — one box spans your library and online sources, with live
per-source streaming and library matching._

![A download in progress](docs/screenshots/download-in-progress.png)
_A one-click spotDL download in progress, with live WebSocket progress._

![The player](docs/screenshots/player.png)
_The web player — queue, shuffle, repeat, seek, and keyboard shortcuts._

## The core loop

1. **Search everywhere** — one search box spans your library and online sources
   (e.g. keyless Deezer or configured Spotify) at once, streaming results as each source responds.
2. **See what you already have** — results are matched against your library
   (by ISRC/metadata), so you instantly know what is missing.
3. **One-click download** — missing tracks download via spotDL into your music
   folder; live progress streams over a WebSocket.
4. **It just appears** — when the download finishes, Reverb rescans your library
   and the track flips to in-library — ready to play, in the same row.

## Features

- Unified library browsing (artists / albums / playlists) backed by a
  Subsonic/Navidrome server.
- Gapless-feeling web player with queue, shuffle, repeat, seek, and keyboard
  shortcuts, plus Play next, a sleep timer, an equalizer and volume
  normalization.
- Likes and a Liked Songs page, and followed artists with new-release alerts.
- Playlists you can share with other people on the server, to view or edit
  together.
- Typo-tolerant library search, and browsing by genre, mood and decade.
- Selectable streaming quality, for slower or metered connections.
- Live synced lyrics from local LRC files or LRCLIB, with an in-player preview,
  fullscreen view, synchronized scrolling, and click-to-seek.
- "Search Everywhere" with live per-source streaming (SSE) and library matching
  — Deezer works keyless out of the box; add Spotify credentials for its catalog.
- One-click spotDL downloads with live progress and auto play-when-ready, plus
  optional authenticated YouTube cookies and automatic cooldown/retry pacing for
  rate limits and bot challenges.
- Its own recommendation engine: radio from any song, artist or genre, daily and
  custom mixes, and Discover Weekly, which downloads new music ahead of time and
  keeps what you add to a playlist (configurable). Optional audio analysis on a
  GPU adds "sounds like" picks; see [sidecar/analysis](sidecar/analysis/README.md).
- A documented API for native clients, with device logins, library sync and
  offline play reporting; see [docs/api-clients.md](docs/api-clients.md).
- Pluggable adapters (library / search / downloader) configured in-app, with a
  first-run setup wizard.
- Single static binary, SPA embedded; ships as one Docker image (Python3 +
  ffmpeg + pinned spotDL included).
- Responsive UI (desktop + mobile), installable as a PWA with OS media-key /
  lock-screen playback controls.

## Quick start (Docker Compose)

No clone or build needed — Compose pulls the published image:

```bash
mkdir reverb && cd reverb
curl -O https://raw.githubusercontent.com/maxjb-xyz/reverb/main/docker-compose.yml
mkdir music
docker compose up -d
```

Open http://localhost:8090 and finish the first-run wizard. Reverb uses the
`./music` folder for downloads, keeps its database in a managed Docker volume, and
bundles both the music server and downloader — no extra containers or configuration
are needed.

To use an existing music folder, pin a version, or configure Spotify, download
[.env.example](.env.example) as `.env` and uncomment the settings you need. Add
the keyless **Deezer** search adapter in Settings after setup. Full deployment,
backup, and reverse-proxy guidance is in [docs/deployment.md](docs/deployment.md).

## Library backends

By default Reverb runs a **bundled music server** (Navidrome) inside the same
container — just mount your music at `/music` and start it. Nothing else to set up.

Prefer your own server? In **Settings → Library backend**, switch to **External
Subsonic** and add your Navidrome/Subsonic server under **Admin**. In external
mode nothing extra runs inside the Reverb container.

## Configuration reference

Reverb is configured by flags, environment variables, and the in-app Settings UI.
**Precedence: flags > environment > defaults.**

### Flags

| Flag | Default | Description |
| --- | --- | --- |
| `--port` | `8090` | HTTP listen port |
| `--db` | `./data/reverb.db` | SQLite database path |
| `--dev` | `false` | Dev mode (proxies the Vite dev server) |

### Environment variables

| Variable | Description |
| --- | --- |
| `REVERB_PORT` | HTTP listen port (same as `--port`); defaults to `8090` |
| `REVERB_DB` | SQLite path (same as `--db`); the Docker image defaults this to `/data/reverb.db` |
| `REVERB_DEV=1` | Enable dev mode |
| `REVERB_DOWNLOAD_DIR` | Directory spotDL downloads into **and** the folder the bundled Navidrome serves. The Docker image defaults this to `/music` |
| `REVERB_DOWNLOAD_WORKERS` | Concurrent spotDL jobs; defaults to `2`, accepts `1`–`4`. This improves batch throughput, not a single track's transfer rate. |
| `REVERB_ADMIN_PASSWORD` | Seed the admin password on first run only (ignored once setup is complete). **Unset it after first boot.** |
| `REVERB_SPOTIFY_CLIENT_ID` | Spotify app Client ID (alternative to setting it in the Settings UI) |
| `REVERB_SPOTIFY_CLIENT_SECRET` | Spotify search adapter Client Secret (overrides stored config) |
| `REVERB_ELEVENLABS_API_KEY` | ElevenLabs key for the DJ voice provider (overrides stored config) |
| `REVERB_ANTHROPIC_API_KEY` | Anthropic key for the Claude DJ writer provider (overrides stored config) |
| `REVERB_PYTHON` | Python used to set up the built-in DJ voice (default `python3`) |
| `REVERB_VOICE_THREADS` | CPU threads the built-in DJ voice may use (default half the cores, at most 4) |
| `REVERB_LIBRARY_PASSWORD` | Subsonic/Navidrome library adapter password (overrides stored config) |
| `REVERB_SPOTDL_PATH` | Path to the spotDL binary. Defaults to the bundled one; rarely needed |
| `REVERB_TRANSCODE_CACHE_MB` | Disk space for the smaller copies made for the High, Normal and Low streaming qualities, in megabytes; defaults to `2048` (about 400 songs at Normal). The least recently played go first. They live in `transcodes/` beside the database and are safe to delete. `0` turns them off, so every quality streams the original file |
| `REVERB_FFMPEG_PATH` | Path to ffmpeg, used for those copies and the Discord bot. Defaults to the bundled one; rarely needed |
| `REVERB_NAVIDROME_BIN` | Path to the Navidrome binary for bundled library mode. Defaults to the bundled one; rarely needed |
| `REVERB_NAVIDROME_LISTEN_ADDRESS` | Address for bundled Navidrome. Defaults to `127.0.0.1` inside the container; set to `0.0.0.0` only when deliberately sharing it through a private Docker network or localhost-only port mapping. |

Secrets (`REVERB_*_SECRET`, `REVERB_*_PASSWORD`, `REVERB_ADMIN_PASSWORD`) should be
provided via environment / `.env` only — never committed. `.env` is gitignored;
`.env.example` is the committed template. `REVERB_ADMIN_PASSWORD` is read **only on
first run** to seed the admin account; once setup is complete it is ignored, so
unset it after the first boot rather than leaving a plaintext password in your
environment.

### Exposing Reverb to the internet

Reverb serves plain HTTP and relies on a same-origin session cookie. Before you
expose it beyond a trusted LAN, put it behind a **TLS-terminating reverse proxy**
(Caddy, nginx, Traefik, …). The proxy MUST set/overwrite the `X-Forwarded-Proto`
header so Reverb can tell that the original request was HTTPS. See
[docs/deployment.md](docs/deployment.md#reverse-proxy--tls) for ready-to-use
Caddy and nginx configs.

## Legal & ethical use

Reverb is a tool for **personal use with content you have the legal right to
access and download**. By using Reverb you agree that:

- You are responsible for complying with the laws of your jurisdiction and the
  **terms of service** of every service you connect Reverb to (your music server,
  Spotify, etc.). Reverb does not grant any rights to content.
- **spotDL is a separate, third-party tool** that Reverb invokes. Reverb does not
  host, distribute, or provide any copyrighted content; it orchestrates tools you
  configure. How you use spotDL is your responsibility.
- Reverb is intended for downloading music **you own or are otherwise legally
  entitled to** (e.g. content you have purchased or that is freely licensed). Do
  not use Reverb to infringe copyright.
- Reverb is provided **"as is", without warranty of any kind**. The authors are
  not liable for misuse. See the [LICENSE](LICENSE).

## Architecture overview

Reverb is a **modular monolith**: a single Go binary organized around clean
**adapter seams** — `library` (Subsonic/Navidrome), `search` (Deezer / Spotify), and
`downloader` (spotDL) — each registered explicitly at the composition root (no
`init()` side-effects). The frontend is a React/TypeScript SPA embedded into the
binary at build time (`-tags prod`). State and events flow through an in-process
EventBus that backs both the WebSocket and the download manager. The full design
rationale follows those explicit adapter boundaries and the package-level tests.
The HTTP API is documented in OpenAPI, served live at `/api/v1/openapi.yaml`. To
build an app on it, start with [docs/api-clients.md](docs/api-clients.md).

## Development & contributing

See [CONTRIBUTING.md](CONTRIBUTING.md)

## License

**AGPL-3.0-only** — chosen because Reverb is a network-served, self-hosted app
that bundles GPL-family tooling (spotDL); AGPL keeps modifications open for a
networked service and matches the self-hosted-media-server tradition. See
[LICENSE](LICENSE).
