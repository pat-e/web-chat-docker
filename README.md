# web-chat-docker

A small, self-hosted web chat built for home networks and shared flats. It runs as a single Go binary on Alpine Linux (~10 MB download, ~6–8 MB RAM) with everything bundled inside—no external CDNs, so it works completely offline on your LAN and loads cleanly on desktop, phones, and tablets (Chrome, Firefox, and Safari).

```sh
docker pull ghcr.io/pat-e/web-chat-docker:latest
```

## What it does

- **Rooms & direct messages** — Starts with `#home`, `#shopping`, and `#random`. Online housemates show up in the sidebar so you can open a 1-on-1 DM in one tap.
- **Synced across devices** — Unread counts live on the server, so reading messages on your phone clears the badge on your laptop or tablet.
- **Photos, videos & files** — Share files via the clip button, drag-and-drop, or clipboard paste (`Ctrl+V`). Images, video, and audio preview inline based on their actual file type; everything else (including SVG, HTML, and PDF) downloads safely as an attachment. Files uploaded but never sent are cleaned up automatically after 1–2 hours.
- **Everyday comforts** — Light and dark themes (following your system setting by default), typing indicators, quick emoji reactions, message search (including filenames), deleting your own messages, a built-in emoji picker, and automatic reconnect with an offline send queue.
- **Optional household passphrase & `/admin`** — Leave it open on a trusted home LAN, or set `CHAT_PASSWORD` for a single shared passphrase (remembered for a year per browser). Use `/admin` to create, clear, or delete rooms, check storage usage, or reset the chat.
- **Built for Docker** — Multi-arch (`linux/amd64`, `linux/arm64`) Alpine image with `PUID`/`PGID`/`UMASK`/`TZ` support, a built-in `/healthz` healthcheck, and optional `BASE_PATH` routing for reverse proxies.

## Quick start

Works out of the box with Docker Compose on any Linux host, Raspberry Pi, or NAS (Synology, UGREEN, Unraid, Portainer):

```sh
docker compose up -d
```

Then open:

- **Chat:** `http://<your-server-ip>:5000`
- **Admin:** `http://<your-server-ip>:5000/admin`

Every option has a sensible default, so you don't even need a `.env` file to try it. To customize the title, set a household passphrase, or lock down `/admin`, copy `.env.example` to `.env`, edit the values you want, and restart:

```sh
cp .env.example .env
# edit .env
docker compose up -d
```

By default, `docker-compose.yml` pulls `ghcr.io/pat-e/web-chat-docker:latest` and stores all persistent data in `./data` next to the Compose file:

| Path | Contents |
| --- | --- |
| `./data/chat.db` | SQLite database (WAL mode) with rooms, messages, DMs, reactions, and read state. |
| `./data/uploads/` | Shared photos, videos, and files. |
| `./data/.secret` | Auto-generated cookie signing key (`0600`) when `SECRET_KEY` is left empty. Keep `./data` private. |

*(To build the image locally instead of pulling from GHCR, uncomment `build: .` in [docker-compose.yml](docker-compose.yml) and run `docker compose up -d --build`.)*

## Configuration

Set these in `.env` (or directly in `docker-compose.yml`). In `.env`, wrap values containing `$`, `#`, or spaces in single quotes (for example, `APP_TITLE='Our Flat'`).

| Variable | Default | Purpose |
| --- | --- | --- |
| `APP_TITLE` | `Home Chat` | Name shown in the sidebar, browser tab, and login screen. |
| `CHAT_PASSWORD` | empty | Shared household passphrase. Leave empty for open access on your LAN. Changing it signs out existing browsers. |
| `ADMIN_USER` | `admin` | Username for HTTP Basic auth on `/admin` when `ADMIN_PASSWORD` is set. |
| `ADMIN_PASSWORD` | empty | Password for `/admin`. Leave empty so anyone who can open the chat can also manage rooms. |
| `MAX_UPLOAD_MB` | `25` | Maximum upload size per file, in MB. |
| `PUID` / `PGID` | `1000` / `1000` | Linux UID/GID that owns files in `/data`. Run `id` on your host to check yours. |
| `UMASK` | `002` | File permission mask for newly created files (`002` = user/group read-write, `022` = user read-write). |
| `TZ` | `UTC` | Container timezone (for example, `Europe/Berlin` or `America/New_York`). Chat timestamps are always shown in each browser's local time. |
| `BASE_PATH` | empty | Subpath when served behind a reverse proxy, such as `/chat`. Works whether or not your proxy strips the prefix. |
| `SECRET_KEY` | empty | Signs session cookies. If left empty, a random key is generated once and saved to `/data/.secret`. |

For standalone `docker run` or running from source, you can also set `HOST` (default `0.0.0.0`), `PORT` (default `5000`), and `DATA_DIR` (default `/data`). With Compose, just change the left side of `5000:5000` if port `5000` is already taken.

## Good to know

- **Your name is your identity.** This is intentionally built for a trusted household without user accounts. Use the same name across your phone, tablet, and desktop to keep your DMs and unread badges in sync. Anyone who types that same name can see those DMs and delete those messages—`CHAT_PASSWORD` keeps outsiders out, not housemates from each other. Using **Change name** renames your identity across your past messages, DMs, and reactions and posts a short notice in those conversations (use **Sign out** first if you want to switch to someone else's name).
- **Brute-force protection.** Ten wrong passwords within 5 minutes temporarily block that IP address on `/login` and `/admin` until the window expires. Behind a reverse proxy, requests share the proxy's source IP.
- **Upgrading from v1.1 (Python/Flask)?** See [migration.md](migration.md) for the exact `docker-compose.yml` and `.env` changes. History from v1.1 isn't migrated; if you point `./data:/data` at an old `chat.db`, the server automatically renames it to `chat-old-<timestamp>.db` on first start and begins with a fresh database.

## Reverse proxy (Nginx Proxy Manager & nginx)

### Nginx Proxy Manager (NPM)

Works cleanly behind NPM on a dedicated hostname (for example, `https://chat.example.com`):

1. Point the Proxy Host to `http://<host-ip>:5000` (or `http://web-chat:5000` on a shared Docker network).
2. Turn **Websockets Support** **ON** and leave **Cache Assets** **OFF**.
3. Enable your SSL certificate / **Force SSL** as usual. Leave `BASE_PATH` empty unless you mount the chat under a subpath via a Custom Location.
4. *(Optional)* If large uploads return HTTP `413`, add `client_max_body_size 30m;` in the **Advanced** tab.

Both the server and browser send keepalive pings every 20–25 seconds, so WebSocket connections stay open under NPM's default 60-second proxy timeout.

### Plain nginx (subpath example)

If you serve the chat under a subpath like `https://example.com/chat/`, set `BASE_PATH=/chat` in `.env`, bind the container port to `127.0.0.1:5000:5000`, and forward WebSockets:

```nginx
location /chat/ {
    proxy_pass http://127.0.0.1:5000;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-Host $host;
    proxy_set_header X-Forwarded-Proto $scheme;
    client_max_body_size 30m;
}
```

`/healthz` never requires authentication, so container healthchecks and reverse-proxy probes work even when `CHAT_PASSWORD` is enabled.

## Building & testing from source

Build the multi-stage Alpine image locally:

```sh
docker build -t web-chat-docker .
```

Run `go vet` and the full test suite with the race detector (requires Go 1.25+ and a C compiler for `-race`):

```sh
go vet ./...
go test -race ./...
```

If Go isn't installed on your machine, you can run the same checks inside Docker:

```sh
docker run --rm -u "$(id -u):$(id -g)" -v "$PWD":/src -w /src \
  -e GOCACHE=/tmp/gocache -e GOPATH=/tmp/gopath \
  golang:1.25-bookworm sh -c 'go vet ./... && go test -race ./...'
```
