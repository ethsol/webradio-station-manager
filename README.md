**English** | [Magyar](README.hu.md)

# WebRadio Station Manager

Cross-platform, browser-based station list, metadata, and logo manager with an embedded Go helper server for ESP32-S3 web radios (primarily [FusionBeat](https://github.com/SimZs/FusionBeat/tree/main)).

Repository: <https://github.com/ethsol/webradio-station-manager>

![WebRadio Station Manager UI](docs/images/main-en.png)

## Overview

**WebRadio Station Manager** is an independent, from-scratch Go + React application designed to manage web radio playlists, song metadata sources, and station logos from any desktop OS (Windows, Linux, macOS) or Docker container — without browser CORS, Mixed Content, Private Network Access, or non-standard `ICY 200 OK` stream restrictions.

> This project does **not** contain source code from the original Windows Station Manager utility or from the FusionBeat firmware. It is not an official FusionBeat component, but an independent compatible tool.

## Key Features

- **FusionBeat V3 editor with learned gain passthrough**: Edit station name, URL, favorite flag (`0`/`1`, max. 96 unique URLs), EQ genre, and `MetaSource` (MyOnlineRadio ID or status URL). Optional 6th column (`LearnedGainTenthsDB`, `-15.0` to `+6.0` dB) is preserved unchanged on read, edit, and export.
- **File operations & validation**: Open, Merge (`skip` / `fill` / `replace` duplicate strategies), Save/Export (`#FUSIONBEAT_PLAYLIST_V3`), reordering, bulk selection, and Undo/Redo. Real-time client and server validation enforces firmware limits (512 stations, 96 favorites, 256 KiB payload).
- **Raw ICY 200 OK / Ogg / Icecast META Manager**: Background worker pool probing streams directly over raw TCP/HTTP (`ICY 200 OK`, Ogg Vorbis/FLAC tags, Icecast `status-json.xsl` / HTML, Shoutcast stats, Radio Browser fallback) with single, 3-minute, or 5-minute re-sampling and live SSE progress.
- **Radio Browser & MyOnlineRadio search**: Built-in station search against the Radio Browser API and standalone MyOnlineRadio numeric ID lookup.
- **Logo finder & 256 KiB palette PNG converter**: Searches Radio Browser, MyOnlineRadio, Wikimedia Commons, and website icons/favicons, then resizes and quantizes images to firmware-safe PNGs (default `136×136`, `palette256`, max. 256 KiB, `map.csv` management, batch find-missing/selected jobs with SSE).
- **Live ESP32-S3 radio synchronization**: Direct HTTP client (`fusionbeat`, legacy alias `esp32`) with sequential requests behind a mutex, retry on `503`/transient errors, 5-minute `begin`/`end` maintenance lease with guaranteed release, `map.csv` + LittleFS `#storage` 64 KiB reserve check, SHA-256 delta sync, and strict upload order (`map.csv` before playlist reload).
- **Local test file mode**: Staging workspace mode (`local`, legacy alias `mock`) for safe offline editing without wearing out the radio's flash memory.
- **Bilingual HU / EN UI with English errors**: Header language switcher persisted in settings and `localStorage`. All backend, API, network, and validation error messages and logs remain in **English** even when the UI is set to Hungarian.
- **Optional stub**: `yobbradio` backend skeleton is kept behind the `ENABLE_YOBBRADIO=false` feature flag and hidden by default.

For detailed protocol, V3 TSV, `map.csv`, and image rules, see [docs/architecture-and-protocol.md](docs/architecture-and-protocol.md).

## Screenshots

### META Manager (Two-Pass ICY / Ogg / Icecast Analyzer)
![WebRadio Station Manager — META Manager](docs/images/meta-en.png)

## Installation & Quick Start

### 1. Prebuilt Release Binaries (Recommended)

Download the archive/binary for your platform from the [GitHub Releases](https://github.com/ethsol/webradio-station-manager/releases) page:

- **Windows (64-bit)**: `webradio-station-manager-windows-amd64.exe`
- **Linux (x86_64)**: `webradio-station-manager-linux-amd64`
- **Linux (ARM64)**: `webradio-station-manager-linux-arm64`
- **macOS (Intel)**: `webradio-station-manager-darwin-amd64`
- **macOS (Apple Silicon)**: `webradio-station-manager-darwin-arm64`

You can verify downloads against `SHA256SUMS.txt` attached to each release.

**Windows quick start:**
1. Place `webradio-station-manager-windows-amd64.exe` in any folder.
2. Double-click it — it binds to `127.0.0.1:8080` by default (no firewall prompt) and opens your browser automatically. If port `8080` is busy, it picks a free port in `8081..8099`.
3. In the header, switch to **FusionBeat radio**, enter the radio's IP or hostname (e.g. `192.168.1.50` or `fusionbeat.local`), and click **Test connection** then **Read from radio**.
4. Edit playlists and logos locally, then click **Write to radio** to sync changes.
5. Press `Ctrl+C` or close the console window to exit.

**Linux / macOS quick start:**
```bash
chmod +x webradio-station-manager-linux-amd64
./webradio-station-manager-linux-amd64
```

### 2. Docker (`docker compose`)

The container runs with `LISTEN_ADDR=:8080`, `NO_BROWSER=1`, and `ENABLE_YOBBRADIO=false` by default:

```bash
git clone https://github.com/ethsol/webradio-station-manager.git
cd webradio-station-manager
docker compose up --build
```

Open `http://127.0.0.1:8080` in your browser.
*(On Linux, uncomment `network_mode: host` and comment out `ports:` in `docker-compose.yml` if you need `.local` mDNS hostname resolution.)*

### 3. Build from Source

The default branch of this repository is **`master`**. Prerequisites: **Go 1.22+** and **Node.js 20+**.

```bash
git clone https://github.com/ethsol/webradio-station-manager.git
cd webradio-station-manager

# 1. Build the frontend (required for go:embed)
cd web && npm ci && npm run build && cd ..

# 2. Vet, test, and run locally
go vet ./...
go test -race -v ./...
go run ./cmd/server
```

### Cross-Compiling Standalone Binaries

Build with `CGO_ENABLED=0` and embed the version string using `-ldflags`:

```bash
# 1. Build the embedded frontend first
cd web && npm ci && npm run build && cd ..

# 2. Windows (64-bit)
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-windows-amd64.exe ./cmd/server

# 3. Linux (amd64 / arm64)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-linux-amd64 ./cmd/server
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-linux-arm64 ./cmd/server

# 4. macOS (amd64 / arm64)
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-darwin-amd64 ./cmd/server
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 \
  go build -trimpath -ldflags="-s -w -X main.version=1.0.0" \
  -o webradio-station-manager-darwin-arm64 ./cmd/server
```

## CLI Flags & Environment Variables

| Flag | Env var | Default | Description |
|---|---|---|---|
| `--lan` | — | `false` | Bind to all network interfaces (`:8080`) for LAN/Docker access |
| `--listen` | `LISTEN_ADDR` | `127.0.0.1:8080` | Explicit listen address (auto-scans `8080..8099` when unset) |
| `--no-browser` | `NO_BROWSER` | `false` | Do not open the default browser automatically on startup |
| `--data-dir` | `MOCK_RADIO_DIR` | `./data/mock-radio` | Local staging workspace directory |
| — | `MOCK_SEED` | `true` | Seed sample stations when the staging directory is empty |
| — | `ENABLE_YOBBRADIO` | `false` | Show the experimental YobbRadio stub mode in the UI |

## Author

- **László "Macsek" Szabó** ([@ethsol](https://github.com/ethsol))
- Project repository: <https://github.com/ethsol/webradio-station-manager>

## Credits

This project is an independent, from-scratch Go + React implementation and is **not** an official FusionBeat component. Grateful acknowledgements go to:

- **Scott Barber** — creator of the original Station Manager concept and workflow (*"Station Manager was originally conceived and developed by Scott Barber"*, referenced in `tools/stationmanager_readme.md`).
- **Simon Zsolt (SimZs)** — creator of the [FusionBeat](https://github.com/SimZs/FusionBeat) project, the ESP32-S3 firmware, and the radio-side protocol (V3 playlist format, `map.csv`, HTTP endpoints, and logo specification).

## Disclaimer & Third-Party Services

- **External services**: Stream probing, station search, metadata lookup, and logo discovery communicate with external third-party services including the **Radio Browser API**, **Wikimedia Commons**, **MyOnlineRadio**, and individual radio stream/website hosts. Availability and responses depend on those services.
- **Trademarks & copyright**: All station logos, names, audio streams, and metadata belong to their respective radio stations and rights holders.
- **Warranty**: This software is provided **"AS IS"**, without warranty of any kind (see [LICENSE](LICENSE)). Always create a playlist backup using **Save (Export)** before writing changes to your radio.

## License

Released under the [MIT License](LICENSE).
Copyright (c) 2026 László Szabó (ethsol).
