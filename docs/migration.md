# Migrating from v1.1

If you are upgrading an existing `web-chat-docker` deployment from the older `v1.1` branch, both `docker-compose.yml` and `.env` need a few small updates before you pull the new image.

## What changed

| Area | v1.1 | Current version |
| --- | --- | --- |
| Data volume | `./data:/app/instance` | **`./data:/data`** |
| Environment loading | `env_file: [.env]` | `environment:` using `${VAR:-default}` (Compose still reads `.env` automatically, and works without one) |
| Database (`chat.db`) | 4 default rooms | New SQLite WAL schema (`#home`, `#shopping`, `#random`). **Old messages are not migrated.** |
| File ownership | Ran as `root` | Runs as `PUID:PGID` (default `1000:1000`) via `su-exec` |
| `SECRET_KEY` | Required (`change-me` fallback) | Optional — leave empty to auto-generate a strong key in `./data/.secret` |
| `ADMIN_USER` / `ADMIN_PASSWORD` | Supported | Unchanged — your existing values keep working |
| New optional settings | — | `APP_TITLE`, `CHAT_PASSWORD`, `MAX_UPLOAD_MB`, `PUID`, `PGID`, `UMASK`, `TZ`, `BASE_PATH` |
| Port | `5000` | `5000` (unchanged) |

> **What happens to your old `chat.db`?**
> On first start, if `./data/chat.db` uses the old v1.1 tables, the server automatically renames it to `./data/chat-old-<timestamp>.db` and creates a fresh database. If you want a completely clean slate, you can also clear `./data` before starting.

## Step-by-step migration

### 1. Stop the v1.1 container

```sh
docker compose down
```

Optional: back up `./data` if you want to keep a copy of the old history:

```sh
cp -a ./data ./data-v1.1-backup
```

### 2. Update `docker-compose.yml`

Replace the old `env_file` and `/app/instance` mount with the new `/data` mount and `environment` block. Keep your custom host port on the left side of `ports` (and any custom Docker `networks:` used for Nginx Proxy Manager):

```yaml
services:
  web-chat:
    image: ghcr.io/pat-e/web-chat-docker:latest
    container_name: web-chat
    restart: unless-stopped

    ports:
      - "5000:5000"

    volumes:
      - ./data:/data

    environment:
      PUID: "${PUID:-1000}"
      PGID: "${PGID:-1000}"
      UMASK: "${UMASK:-002}"
      TZ: "${TZ:-UTC}"
      APP_TITLE: "${APP_TITLE:-Home Chat}"
      MAX_UPLOAD_MB: "${MAX_UPLOAD_MB:-25}"
      CHAT_PASSWORD: "${CHAT_PASSWORD:-}"
      ADMIN_USER: "${ADMIN_USER:-admin}"
      ADMIN_PASSWORD: "${ADMIN_PASSWORD:-}"
      BASE_PATH: "${BASE_PATH:-}"
      SECRET_KEY: "${SECRET_KEY:-}"
```

### 3. Update `.env`

Your existing `ADMIN_USER`, `ADMIN_PASSWORD`, and generated `SECRET_KEY` continue to work:

- If `SECRET_KEY` is still `change-me`, clear it (`SECRET_KEY=`) so the container generates a random key in `./data/.secret`.
- Optionally set `APP_TITLE`, `CHAT_PASSWORD`, `PUID`/`PGID` (run `id` on your host), and `TZ` (for example, `Europe/Berlin`).
- Wrap any value containing `$`, `#`, or spaces in single quotes (for example, `APP_TITLE='Our Flat'`).

### 4. Pull and start

```sh
docker compose pull
docker compose up -d
docker compose logs --tail=30
```

### 5. Check Nginx Proxy Manager (if used)

If you proxy the chat through Nginx Proxy Manager, open your Proxy Host and verify **Websockets Support** is turned **ON** and **Cache Assets** is **OFF**. See [reverse-proxy.md](reverse-proxy.md) for the full setup notes.

## Rolling back to v1.1

1. Stop the container: `docker compose down`
2. Restore the old database: `mv ./data/chat-old-<timestamp>.db ./data/chat.db`
3. Build from the preserved `v1.1` branch (or restore your previous `docker-compose.yml` with `./data:/app/instance`).
