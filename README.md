# web-chat-docker

A simple, self-hosted web chat for home networks and shared flats. It ships as a tiny Alpine Linux container (~10 MB download, ~6–8 MB RAM) with everything bundled inside—no external CDNs, so it works completely offline on your LAN across desktop, phones, and tablets.

![Home Chat screenshot](docs/screenshot.webp)

```sh
docker pull ghcr.io/pat-e/web-chat-docker:latest
```

## Highlights

- **Rooms & direct messages** — Starts with `#home`, `#shopping`, and `#random`, plus live online presence and 1-on-1 DMs.
- **Synced across devices** — Unread counts stay in sync between your phone, tablet, and desktop.
- **Photos, videos & files** — Share via button, drag-and-drop, or paste (`Ctrl+V`) with inline previews and automatic cleanup of unsent uploads.
- **Everyday comforts** — Light and dark themes, typing indicators, quick emoji reactions, message search, retroactive name changes, built-in emoji picker, and automatic reconnect.
- **Simple privacy & `/admin`** — Leave open on your home LAN or set one shared `CHAT_PASSWORD`, and manage rooms or reset history at `/admin`.

## Quick start

Works out of the box with Docker Compose on any Linux host, Raspberry Pi, or NAS:

```sh
docker compose up -d
```

Then open:

- **Chat:** `http://<your-server-ip>:5000`
- **Admin:** `http://<your-server-ip>:5000/admin`

Every setting has a default, so no `.env` file is required to get started. To customize the title, set a household passphrase, or protect `/admin`, copy `.env.example` to `.env`, edit the options you want, and run `docker compose up -d` again. All data (database, uploads, and session key) lives in `./data`.

## Documentation

- [Configuration & options](docs/configuration.md) — Environment variables, `./data` layout, household identity, and rate limiting
- [Reverse proxy (Nginx Proxy Manager & nginx)](docs/reverse-proxy.md) — HTTPS, WebSockets, subpath routing (`BASE_PATH`), and `/healthz`
- [Building & testing from source](docs/development.md) — Local Docker builds and running the Go test suite in `src/`
- [Migrating from v1.1](docs/migration.md) — Updating an older `docker-compose.yml` and `.env`

## License

[MIT](LICENSE)
