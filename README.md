<div align="center">

<img src="docs/logo.svg" width="64" height="64" alt="SuperSSS Logo" />

# SuperSSS

**FUSE-Optimized Web File Manager, Media Streamer, Remote Downloader & Browser Grabber**

Built as a single, zero-dependency Go binary (`CGO_ENABLED=0`) designed specifically for Linux VPS servers running virtual Google Drive mounts (`rclone mount` / `google-drive-ocamlfuse`).

[![Go Version](https://img.shields.io/badge/Go-1.24+-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev)
[![Zero Dependencies](https://img.shields.io/badge/Dependencies-0%20External-00E599?style=flat-square&labelColor=0A0A0A)](go.mod)
[![Manifest V3](https://img.shields.io/badge/Extension-Manifest%20V3-FFFFFF?style=flat-square&labelColor=0A0A0A)](extensions/browser/manifest.json)
[![License: MIT](https://img.shields.io/badge/License-MIT-00E599?style=flat-square&labelColor=0A0A0A)](LICENSE)

</div>

---

## Overview

Running generic web file managers on top of `rclone mount` or FUSE virtual filesystems often causes rate-limit spikes, broken uploads, `EXDEV` move errors, and sluggish directory listings. **SuperSSS** solves this with a FUSE-first architecture:

- **Single Static Binary (~8 MB)**: Embedded Web UI (`//go:embed`) and downloadable Browser Grabber Extension bundle — zero Node.js runtime, zero database, zero external Go dependencies.
- **Staging-First I/O**: Chunked uploads, remote HTTP/HLS downloads, and archive extractions stage on fast local VPS SSD/NVMe storage first, then commit sequentially into your virtual mount.
- **Minimalist Vercel × Neon UI**: Dark-first (`#000000` canvas, `#00E599` accent, strict `0px` border radius) with Light Mode toggle, `Ctrl+K` Command Palette, real-time SSE updates, and responsive Desktop / Tablet / Mobile layouts.

---

## Features

| Module | Capabilities |
|---|---|
| **Multi-Mount FUSE Storage** | Mount 1 or multiple roots (`GDrive=/mnt/gdrive,Media=/mnt/gdrive2`), 15s TTL directory cache with mutation invalidation, stale mount detection (`ENOTCONN`), disk quota stats, and `EXDEV`-safe cross-mount move/copy. |
| **File Operations** | List & Grid views, breadcrumbs, sorting, bounded cancellable recursive search, zero-temp streaming `.zip` download, server-side **Extract Archive** (`.zip`, `.tar.gz`, `.tgz`, `.tar` with Zip-Slip guard), **Batch Rename** (plain/regex find-replace, prefix, suffix, numbering + live conflict preview), inline text editor (`<2 MB`), and **Trash / Recycle Bin** (soft delete, restore, empty). |
| **Media Streamer** | Theater `#000000` lightbox, HTTP `Range 206` video/audio streaming, image gallery, PDF viewer, automatic sibling `.srt`/`.vtt` subtitle loading (on-the-fly `.srt` → WebVTT conversion), and 6-hour HMAC **Signed Stream URLs** (`/api/stream/{ticket}` & `vlc://`) for VLC, MPV, and MX Player. |
| **Chunked Resumable Upload** | Drag-and-drop files & nested folders, 3-worker parallel 8 MB chunk uploads (`WriteAt`), fingerprint auto-resume across interruptions, and async sequential FUSE commit. |
| **Remote & Native HLS Downloader** | Persistent download queue with Direct HTTP/HTTPS `Range` pause/resume, forwarded request headers (`Referer`, `Origin`, `User-Agent`, `Cookie`), SSRF private-IP protection, **Pure-Go HLS (`.m3u8`)** master/media parser with **AES-128** decryption, plus automatic integration with `ffmpeg` (HLS → MP4 remux) and `yt-dlp` when installed. |
| **Browser Grabber & External Clients** | Built-in **Manifest V3 Browser Grabber Extension** (`extensions/browser/`) with live `webRequest` sniffer, DOM page scanner, batch send to VPS, context menu (`Send to SuperSSS`), optional auto-intercept, 1-click `.zip` download from the Web UI (`/api/extension/download`), Bearer API Keys (`sss_live_...`), CORS support, and **Aria2 JSON-RPC 2.0** (`/jsonrpc`). |
| **Public Sharing & Drop-Box** | Read-only **Share Links** (`/s/{token}`) for files/folders and isolated **Drop-Box Upload Requests** (`/drop/{token}`) allowing guests to upload into a single target folder without listing its contents — both supporting expiration, passcodes, and download/upload/size limits. |
| **Real-Time UX** | Server-Sent Events (`/api/events`) for live upload, download, extraction, and filesystem updates + `Ctrl+K` Command Palette. |

---

## Architecture

```mermaid
flowchart LR
    Web["Web UI (Desktop / Mobile)"] -->|"REST · Range 206 · SSE"| App["SuperSSS Go Binary"]
    Ext["Browser Grabber (MV3)"] -->|"Bearer API Key + Headers/Cookies"| App
    Aria["Aria2 Clients"] -->|"POST /jsonrpc"| App
    Guest["Guests (/s/ & /drop/)"] -->|"Scoped Public Links"| App

    subgraph App["SuperSSS Single Binary (Pure Go 1.24+ · Zero External Deps)"]
        UI["Embedded SPA (0px · Vercel × Neon)"]
        Auth["PBKDF2 · HMAC Sessions · API Keys · CORS"]
        SSE["SSE Event Hub (/api/events)"]
        FS["Multi-Mount FUSE Ops · Cache · Trash · Extract"]
        Up["Chunked Upload Manager"]
        DL["Remote Downloader · Native HLS (.m3u8)"]
        Links["Share & Drop-Box Store"]
    end

    Up -->|"1. Local Staging"| Temp["VPS Local Disk (--temp-dir)"]
    DL -->|"1. Local Staging"| Temp
    FS -->|"Extract Staging"| Temp
    Temp -->|"2. Sequential EXDEV-Safe Commit"| Mounts["Virtual Mounts (/mnt/gdrive, /mnt/media)"]
    FS --> Mounts
```

---

## Quick Start (Linux VPS)

### 1. Mount Google Drive with `rclone`

Use `--vfs-cache-mode full` for reliable streaming and random reads over FUSE:

```bash
sudo mkdir -p /mnt/gdrive
rclone mount gdrive: /mnt/gdrive \
  --vfs-cache-mode full \
  --vfs-cache-max-age 24h \
  --dir-cache-time 5m \
  --allow-other \
  --daemon
```

> Enable `user_allow_other` in `/etc/fuse.conf` if running SuperSSS under a non-root user.

### 2. Build from Source

```bash
git clone https://github.com/selonsow/supersss.git
cd supersss

# Build static Linux binary
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o supersss ./cmd/supersss
```

On Windows PowerShell, cross-compile all targets (`linux/amd64`, `linux/arm64`, `windows/amd64`) and package the Browser Grabber extension zip in one command:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/build.ps1
```

### 3. Generate a Production Password Hash & Run

```bash
chmod +x supersss
sudo mv supersss /usr/local/bin/supersss

# Generate PBKDF2-SHA256 hash
supersss hash-password

# Run with single or multiple mount roots
supersss \
  --listen=127.0.0.1:8080 \
  --root="GDrive=/mnt/gdrive,Media=/mnt/gdrive2" \
  --data-dir=/var/lib/supersss \
  --temp-dir=/var/tmp/supersss-staging \
  --username=admin \
  --password-hash="pbkdf2_sha256$..."
```

> **Important:** Always keep `--temp-dir` on local VPS SSD/NVMe storage — never inside the FUSE mount — so upload chunks, downloads, and archive extractions remain fast and atomic.

---

## Production Deployment

Ready-to-use deployment templates are included in [`deploy/`](deploy/):

- **systemd Service**: [`deploy/supersss.service`](deploy/supersss.service)
- **Docker & Docker Compose**: [`deploy/Dockerfile`](deploy/Dockerfile) and [`deploy/docker-compose.yml`](deploy/docker-compose.yml) (uses `:rslave` bind propagation so host `rclone mount` FUSE mounts remain visible inside containers)
- **Caddy (Automatic HTTPS)**: [`deploy/Caddyfile`](deploy/Caddyfile) with `flush_interval -1` for real-time SSE & Range streaming
- **Nginx Reverse Proxy**: [`deploy/nginx.conf`](deploy/nginx.conf) with `client_max_body_size 0` and `proxy_buffering off`

---

## Browser Grabber Extension (Manifest V3)

The **SuperSSS Grabber** extension lives in [`extensions/browser/`](extensions/browser/) and is also embedded directly inside the Go binary for 1-click download from the Web UI.

### Installation

1. Log in to SuperSSS Web UI and open **API Keys & Grabber** (key icon in header or `Ctrl+K`).
2. Create an API key (`downloads:write` or `full`) and copy the `sss_live_...` token.
3. Click **Download (.zip)** (downloads `/api/extension/download`) and extract the archive.
4. Open `chrome://extensions` (Chrome, Edge, Brave, Arc) → enable **Developer mode** → click **Load unpacked** → select the extracted `supersss-grabber` directory.
5. Open the extension popup → **Settings** → enter your **Server URL** and **API Key** → click **Test** → **Save**.

### Capabilities
- Live `webRequest` sniffer for `.mp4`, `.mkv`, `.webm`, `.m3u8`, `.mpd`, audio, and archives with `#00E599` toolbar badge count.
- On-demand **Scan** of page `<video>`, `<audio>`, `<a>`, and Performance Resource Timing entries.
- Batch enqueue directly to any configured mount & folder with forwarded `Referer`, `Origin`, `User-Agent`, and optional `Cookie`.
- Right-click **Send to SuperSSS** context menu & optional **Auto-Intercept** for large browser downloads.

---

## External API & Aria2 JSON-RPC

### REST Batch Download (Bearer API Key)

```bash
curl -X POST https://drive.example.com/api/downloads \
  -H "Authorization: Bearer sss_live_your_key" \
  -H "Content-Type: application/json" \
  -d '{
    "mount": "gdrive",
    "dir": "/Downloads",
    "items": [
      {
        "url": "https://cdn.example.com/video/master.m3u8",
        "filename": "lecture.mp4",
        "mode": "hls",
        "headers": { "Referer": "https://example.com/" }
      }
    ]
  }'
```

### Aria2 JSON-RPC 2.0 (`/jsonrpc`)

Compatible with Aria2 browser extensions and CLI clients using `token:<api_key>`:

```bash
curl -X POST https://drive.example.com/jsonrpc \
  -H "Content-Type: application/json" \
  -d '{
    "jsonrpc": "2.0",
    "id": "1",
    "method": "aria2.addUri",
    "params": [
      "token:sss_live_your_key",
      ["https://cdn.example.com/archive.tar.gz"],
      { "dir": "/Downloads", "out": "archive.tar.gz" }
    ]
  }'
```

---

## Configuration Reference

| CLI Flag | Environment Variable | Default | Description |
|---|---|---|---|
| `--listen` | `SUPERSSS_LISTEN` | `:8080` | HTTP bind address |
| `--root` | `SUPERSSS_ROOTS` | Working dir | Single path or comma-separated `Name=/path` mounts |
| `--data-dir` | `SUPERSSS_DATA_DIR` | `./data` | Persistent metadata (secret key, API keys, shares, queue) |
| `--temp-dir` | `SUPERSSS_TEMP_DIR` | OS temp | Local VPS staging directory |
| `--username` | `SUPERSSS_USER` | `admin` | Admin username |
| `--password` | `SUPERSSS_PASS` | `admin` | Plain password (dev/quick start) |
| `--password-hash` | `SUPERSSS_PASS_HASH` | — | PBKDF2-SHA256 hash (`supersss hash-password`) |
| `--api-key` | `SUPERSSS_API_KEY` | — | Optional static full-scope API key |
| `--cors-origins` | `SUPERSSS_CORS_ORIGINS` | `chrome-extension://*,moz-extension://*` | Allowed CORS origins (supports wildcard `*`) |
| `--cache-ttl` | `SUPERSSS_CACHE_TTL` | `15s` | FUSE directory listing cache TTL |
| `--chunk-mb` | `SUPERSSS_CHUNK_MB` | `8` | Chunked upload size in MB (`1`–`64`) |
| `--max-downloads` | `SUPERSSS_MAX_DOWNLOADS` | `3` | Concurrent remote downloader workers |
| `--max-search-depth` | `SUPERSSS_MAX_SEARCH_DEPTH` | `5` | Maximum recursive search depth |
| `--allow-private-urls` | `SUPERSSS_ALLOW_PRIVATE_URLS` | `false` | Permit downloader requests to private/loopback IPs |
| `--secure-cookie` | `SUPERSSS_SECURE_COOKIE` | `auto` | Session cookie `Secure` flag (`auto`, `true`, `false`) |
| `--base-url` | `SUPERSSS_BASE_URL` | Auto-detected | Public origin used when generating `/s/` & `/drop/` links |

---

## Security Model

- **Authentication**: PBKDF2-SHA256 (210,000 iterations) with constant-time comparison, `HttpOnly` HMAC-SHA256 session cookies, and IP login rate limiting (10 failures / 5 min).
- **CSRF & Sandboxing**: Mutating cookie requests enforce `X-Requested-With` / `Sec-Fetch-Site`; raw user file previews serve strict sandbox CSP headers.
- **Filesystem Containment**: Multi-mount jail blocks `..` traversal and symlink escapes; archive extraction explicitly rejects Zip-Slip paths and symlinks.
- **SSRF Defense**: Remote downloader resolves hostnames and blocks loopback, link-local, RFC1918 private networks, and cloud metadata endpoints by default.
- **Scoped Credentials**: API keys are stored SHA-256 hashed (`apikeys.json`) and support least-privilege `downloads:write` scope.

---

## Development & Testing

```bash
# Static analysis & full test suite
go vet ./...
go test -v -count=1 ./...
```

---

## License

Released under the [MIT License](LICENSE).
